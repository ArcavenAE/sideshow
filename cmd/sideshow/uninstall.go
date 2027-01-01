package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/ledger"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/preserve"
)

const uninstallUsage = "usage: sideshow uninstall <pack>[@<version>] [--yes] [--dry-run]"

var uninstallComponentRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

type uninstallOptions struct {
	name, version string
	yes, dryRun   bool
}

// uninstallPlan is everything one uninstall removes, computed before any of it.
type uninstallPlan struct {
	name      string
	versions  []string
	all       bool
	artifacts []bindings.ManifestEntry
	storeDirs []string
	boundDirs []string
	// markers are left by installs that did not finish.
	markers []string
	packDir string
}

func parseUninstallArgs(args []string) (*uninstallOptions, error) {
	if len(args) < 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return nil, fmt.Errorf("%s", uninstallUsage)
	}
	name, version, pinned := strings.Cut(args[0], "@")
	opts := &uninstallOptions{name: name, version: version}
	if !uninstallComponentRE.MatchString(name) {
		return nil, fmt.Errorf("invalid pack name %q", name)
	}
	if pinned && (!uninstallComponentRE.MatchString(version) || version == "current") {
		return nil, fmt.Errorf("invalid version %q", version)
	}
	for _, a := range args[1:] {
		switch a {
		case "--yes", "-y":
			opts.yes = true
		case "--dry-run":
			opts.dryRun = true
		default:
			return nil, fmt.Errorf("unknown argument: %s\n%s", a, uninstallUsage)
		}
	}
	return opts, nil
}

// runUninstall removes versions of a pack from this machine: what install and
// commands sync wrote, and nothing else. It lists first and removes only with
// --yes. Repos are never written; an enabled repo blocks the removal.
func runUninstall(args []string) error {
	opts, err := parseUninstallArgs(args)
	if err != nil {
		return err
	}
	plan, err := planUninstall(opts)
	if err != nil {
		return err
	}
	plan.print()
	if opts.dryRun {
		return nil
	}
	if !opts.yes {
		return fmt.Errorf("nothing was removed; run again with --yes to remove the list above")
	}
	if err := plan.apply(); err != nil {
		return err
	}
	fmt.Printf("uninstalled %s %s\n", plan.name, strings.Join(plan.versions, ", "))
	if plan.all {
		fmt.Println("Left in place, because sideshow does not record that it added them: Claude Code Read permissions for the store,")
		fmt.Println("custom-skill source registrations, and files that 'project init' or 'init --scope project' put in repos.")
		fmt.Println("See docs/uninstall.md.")
	}
	return nil
}

func planUninstall(opts *uninstallOptions) (*uninstallPlan, error) {
	if err := checkStaysInStore(opts.name, opts.version); err != nil {
		return nil, err
	}
	installed, active, err := pack.InstalledVersions(opts.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the store: %w", err)
	}
	plan := &uninstallPlan{name: opts.name, packDir: filepath.Join(pack.PacksDir(), opts.name)}
	switch {
	case opts.version == "":
		if len(installed) == 0 {
			return nil, fmt.Errorf("%s is not installed", opts.name)
		}
		plan.versions, plan.all = installed, true
	case !slices.Contains(installed, opts.version):
		return nil, fmt.Errorf("%s@%s is not installed", opts.name, opts.version)
	default:
		plan.versions, plan.all = []string{opts.version}, len(installed) == 1
		if opts.version == active && !plan.all {
			return nil, fmt.Errorf("%s %s is the active version; run 'sideshow use %s <another version>' first, or uninstall the whole pack",
				opts.name, opts.version, opts.name)
		}
	}

	if err := checkNoRepoUses(opts.name, plan.versions); err != nil {
		return nil, err
	}

	for _, v := range plan.versions {
		dir := filepath.Join(plan.packDir, v)
		bound := bindings.BoundVariantDir(opts.name, v)
		// Both are checked before anything is removed.
		for _, d := range []string{dir, bound} {
			if err := pack.CheckInStore(d); err != nil {
				return nil, fmt.Errorf("nothing was removed: %w", err)
			}
		}
		if err := preserve.Check(dir); err != nil {
			return nil, err
		}
		plan.storeDirs = append(plan.storeDirs, dir)
		marker, found, err := pack.UnfinishedMarker(opts.name, v)
		if err != nil {
			return nil, err
		}
		if found {
			plan.markers = append(plan.markers, marker)
		}
		if _, err := os.Lstat(bound); err == nil {
			plan.boundDirs = append(plan.boundDirs, bound)
		}
	}
	plan.artifacts, err = bindings.PackEntries(opts.name, plan.versions)
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// checkStaysInStore refuses when the pack's folder, a version in it, or the
// registry points somewhere sideshow did not write.
func checkStaysInStore(name, version string) error {
	packDir := filepath.Join(pack.PacksDir(), name)
	paths := []string{packDir}
	entries, err := os.ReadDir(packDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the store: %w", err)
	}
	for _, e := range entries {
		if e.Name() != "current" && (version == "" || e.Name() == version) {
			paths = append(paths, filepath.Join(packDir, e.Name()))
		}
	}
	for _, p := range paths {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("nothing was removed: %s is a link, which sideshow install does not make; remove the link yourself, then run this again", p)
		}
	}
	packs, err := pack.List()
	if err != nil {
		return fmt.Errorf("read the registry: %w", err)
	}
	for _, p := range packs {
		if p.Name != name {
			continue
		}
		rel, err := filepath.Rel(packDir, p.Path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("nothing was removed: the registry records %s at %s, outside the store folder %s; correct registry.yaml first", name, p.Path, packDir)
		}
	}
	return nil
}

// checkNoRepoUses refuses while the ledger says a repo has one of the versions
// enabled: only disable, run in that repo, can take the enable back.
func checkNoRepoUses(name string, versions []string) error {
	led, err := ledger.Load(ledger.Path())
	if err != nil {
		return err
	}
	dirs := led.RepoDirs()
	sort.Strings(dirs)
	var lines []string
	for _, repo := range dirs {
		row := led.RepoRow(repo, name)
		if row == nil || row.Channel == "claude-mp" || !slices.Contains(versions, row.Version) {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s is enabled in %s", name, row.Version, repo))
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("nothing was removed:\n%s\nIn each repo, run 'sideshow deactivate %s' and then 'sideshow disable %s'",
		strings.Join(lines, "\n"), name, name)
}

func (p *uninstallPlan) print() {
	fmt.Printf("uninstall %s would remove:\n", p.name)
	for _, a := range p.artifacts {
		fmt.Printf("  %s (synced %s)\n", a.Path, a.Kind)
	}
	for _, d := range p.boundDirs {
		fmt.Printf("  %s (rendered copy)\n", d)
	}
	for _, d := range p.storeDirs {
		fmt.Printf("  %s (store version)\n", d)
	}
	for _, m := range p.markers {
		fmt.Printf("  %s (mark of an unfinished install)\n", m)
	}
	if p.all {
		fmt.Printf("  %s and its registry entry\n", p.packDir)
	}
}

func (p *uninstallPlan) apply() error {
	// Bindings go first: if a later step fails, no skill is left pointing at
	// a store that is half gone, and a re-run finds the rest.
	if err := bindings.RemoveEntries(p.name, p.versions, p.artifacts); err != nil {
		return err
	}
	for _, d := range p.boundDirs {
		if err := removeStoreTree(d); err != nil {
			return err
		}
	}
	for _, d := range p.storeDirs {
		if err := removeStoreTree(d); err != nil {
			return err
		}
	}
	for _, m := range p.markers {
		if err := os.Remove(m); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", m, err)
		}
	}
	if p.all {
		if err := os.Remove(filepath.Join(p.packDir, "current")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the current link: %w", err)
		}
		// Only an empty folder goes: anything else in it was not recorded.
		for _, d := range []string{p.packDir, filepath.Dir(bindings.BoundVariantDir(p.name, "x"))} {
			if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fmt.Printf("kept %s: it holds files sideshow did not record\n", d)
			}
		}
	}
	return pack.UpdateRegistry(func(reg *pack.Registry) error {
		var kept []pack.InstalledPack
		for _, entry := range reg.Packs {
			if entry.Name == p.name {
				if p.all {
					continue
				}
				for _, v := range p.versions {
					delete(entry.TreeSHA256, v)
				}
			}
			kept = append(kept, entry)
		}
		reg.Packs = kept
		return nil
	})
}

// removeStoreTree unfreezes and removes one tree sideshow wrote.
func removeStoreTree(dir string) error {
	if err := pack.CheckInStore(dir); err != nil {
		return err
	}
	if err := preserve.Check(dir); err != nil {
		return err
	}
	if err := pack.UnfreezeTree(dir); err != nil {
		return fmt.Errorf("unlock %s: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	return nil
}
