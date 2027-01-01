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
)

const uninstallUsage = "usage: sideshow uninstall <pack>[@<version>] [--yes] [--dry-run]"

var uninstallComponentRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

type uninstallOptions struct {
	name, version string
	yes, dryRun   bool
}

// uninstallPlan is everything one uninstall removes and keeps, computed
// before any of it.
type uninstallPlan struct {
	name      string
	versions  []string
	all       bool
	bindings  *bindings.PackRemoval
	storeDirs []string
	boundDirs []string
	// markers are left by installs that did not finish.
	markers []string
	// keptDirs are folders in the pack's store folder that are not versions.
	keptDirs []string
	current  bool
	packDir  string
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
	unlock, err := pack.LockStore()
	if err != nil {
		return err
	}
	defer unlock()
	plan, err := planUninstall(opts)
	if err != nil {
		return err
	}
	defer plan.bindings.Close()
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
	fmt.Println(strings.TrimSpace(fmt.Sprintf("uninstalled %s %s", plan.name, strings.Join(plan.versions, ", "))))
	if plan.all {
		fmt.Println("Left in place, because sideshow does not record that it added them: Claude Code Read permissions for the store,")
		fmt.Println("custom-skill source registrations, and files that 'project init' or 'init --scope project' put in repos.")
		fmt.Println("See docs/uninstall.md.")
	}
	return nil
}

// checkSpelling refuses a pack name that reaches a store folder spelled
// another way, as a case-insensitive disk allows: the records are matched by
// their exact spelling.
func checkSpelling(name string) error {
	entries, err := os.ReadDir(pack.PacksDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the store: %w", err)
	}
	if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
		return nil
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), name) {
			return fmt.Errorf("nothing was removed: the pack is spelled %s", e.Name())
		}
	}
	return nil
}

// registryEntry returns the registry's entry for the pack, or nil.
func registryEntry(name string) (*pack.InstalledPack, error) {
	packs, err := pack.List()
	if err != nil {
		return nil, fmt.Errorf("read the registry: %w", err)
	}
	for _, p := range packs {
		if p.Name == name {
			return &p, nil
		}
	}
	return nil, nil
}

// isVersion reports whether sideshow can show it installed this folder: the
// pack inside names the version, the registry holds a hash for it, or its
// install did not finish.
func isVersion(name, version string, entry *pack.InstalledPack) (bool, error) {
	if pack.DetectVersion(filepath.Join(pack.PacksDir(), name, version)) == version {
		return true, nil
	}
	if entry != nil && entry.TreeSHA256[version] != "" {
		return true, nil
	}
	return pack.InstallUnfinished(name, version)
}

// checkCurrent refuses a current that is not the link install makes.
func checkCurrent(packDir string) (bool, error) {
	path := filepath.Join(packDir, "current")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return false, fmt.Errorf("nothing was removed: %s is not a link, so sideshow did not make it; move it aside, then run this again", path)
	}
	return true, nil
}

// markedVersions returns the versions with a mark of an unfinished install.
func markedVersions(packDir string) ([]string, error) {
	entries, err := os.ReadDir(packDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the store: %w", err)
	}
	var out []string
	for _, e := range entries {
		if v, ok := strings.CutPrefix(e.Name(), ".installing-"); ok && e.Type().IsRegular() && uninstallComponentRE.MatchString(v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// checkTree refuses a store or bound tree that is not at its own place in the
// store, or that holds protected user state.
func checkTree(dir string) error {
	if err := pack.CheckInStore(dir); err != nil {
		return fmt.Errorf("nothing was removed: %w", err)
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := pack.CheckTreeUnprotected(dir); err != nil {
		return fmt.Errorf("nothing was removed: %w", err)
	}
	return nil
}

func planUninstall(opts *uninstallOptions) (*uninstallPlan, error) {
	if err := checkSpelling(opts.name); err != nil {
		return nil, err
	}
	if err := checkStaysInStore(opts.name, opts.version); err != nil {
		return nil, err
	}
	if err := pack.CheckRegistry(); err != nil {
		return nil, fmt.Errorf("nothing was removed: %w", err)
	}
	entry, err := registryEntry(opts.name)
	if err != nil {
		return nil, err
	}
	dirs, current, err := pack.InstalledVersions(opts.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the store: %w", err)
	}
	plan := &uninstallPlan{name: opts.name, packDir: filepath.Join(pack.PacksDir(), opts.name)}
	var installed []string
	for _, v := range dirs {
		ok, err := isVersion(opts.name, v, entry)
		if err != nil {
			return nil, err
		}
		if ok {
			installed = append(installed, v)
		} else {
			plan.keptDirs = append(plan.keptDirs, filepath.Join(plan.packDir, v))
		}
	}
	marked, err := markedVersions(plan.packDir)
	if err != nil {
		return nil, err
	}
	active := []string{current}
	if entry != nil {
		active = append(active, entry.Version)
	}
	switch {
	case opts.version == "":
		// A run that stopped part way may have left only the entry or a mark.
		if len(installed) == 0 && len(marked) == 0 && entry == nil {
			return nil, fmt.Errorf("%s is not installed", opts.name)
		}
		plan.versions, plan.all = installed, true
	case !slices.Contains(installed, opts.version):
		return nil, fmt.Errorf("%s@%s is not installed", opts.name, opts.version)
	default:
		plan.versions, plan.all = []string{opts.version}, len(installed) == 1
		if !plan.all && slices.Contains(active, opts.version) {
			return nil, fmt.Errorf("%s %s is the active version; run 'sideshow use %s <another version>' first, or uninstall the whole pack",
				opts.name, opts.version, opts.name)
		}
	}

	if err := checkNoRepoUses(opts.name, plan.versions, plan.all); err != nil {
		return nil, err
	}
	if plan.all {
		if plan.current, err = checkCurrent(plan.packDir); err != nil {
			return nil, err
		}
	}

	markVersions := plan.versions
	if plan.all {
		markVersions = marked
	}
	for _, v := range markVersions {
		marker, found, err := pack.UnfinishedMarker(opts.name, v)
		if err != nil {
			return nil, err
		}
		if found {
			plan.markers = append(plan.markers, marker)
		}
	}
	// Every tree is checked before anything is removed.
	for _, v := range plan.versions {
		dir := filepath.Join(plan.packDir, v)
		bound := bindings.BoundVariantDir(opts.name, v)
		for _, d := range []string{dir, bound} {
			if err := checkTree(d); err != nil {
				return nil, err
			}
		}
		plan.storeDirs = append(plan.storeDirs, dir)
		if _, err := os.Lstat(bound); err == nil {
			plan.boundDirs = append(plan.boundDirs, bound)
		}
	}
	plan.bindings, err = bindings.PlanPackRemoval(opts.name, plan.versions, plan.all)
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
// enabled, or any version when all go: only disable, run in that repo, can take
// the enable back. A ledger row that cannot be matched to a repo or a version
// refuses too.
func checkNoRepoUses(name string, versions []string, all bool) error {
	led, err := ledger.Load(ledger.Path())
	if err != nil {
		return fmt.Errorf("nothing was removed: %w", err)
	}
	dirs := led.RepoDirs()
	sort.Strings(dirs)
	var lines []string
	for _, repo := range dirs {
		if !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
			return fmt.Errorf("nothing was removed: %s records a repo as %q, which is not a clean absolute path; correct it first", ledger.Path(), repo)
		}
		row, ok := led.Repos[repo][name]
		if !ok || row.Channel == "claude-mp" {
			continue
		}
		if row.Version == "" {
			return fmt.Errorf("nothing was removed: %s has a row for %s in %s with no version; correct it first", ledger.Path(), name, repo)
		}
		if !all && !slices.Contains(versions, row.Version) {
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
	for _, a := range p.bindings.Remove {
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
	if p.current {
		fmt.Printf("  %s (link to the active version)\n", filepath.Join(p.packDir, "current"))
	}
	if p.all {
		fmt.Printf("  %s and %s, each only if empty\n", p.packDir, p.boundParent())
		fmt.Printf("  the registry entry for %s\n", p.name)
	}
	for _, k := range p.bindings.Keep {
		fmt.Printf("would leave, and stop recording: %s (%s)\n", k.Path, k.Reason)
	}
	for _, d := range p.keptDirs {
		fmt.Printf("would leave: %s (not a version sideshow can show it installed)\n", d)
	}
}

func (p *uninstallPlan) boundParent() string {
	return filepath.Dir(bindings.BoundVariantDir(p.name, "x"))
}

func (p *uninstallPlan) apply() error {
	// Bindings go first: if a later step fails, no skill is left pointing at
	// a store that is half gone, and a re-run finds the rest.
	changed, err := p.bindings.Apply()
	for _, k := range append(slices.Clone(p.bindings.Keep), changed...) {
		fmt.Printf("kept %s (%s); sideshow no longer records it\n", k.Path, k.Reason)
	}
	if err != nil {
		return err
	}
	for _, d := range append(slices.Clone(p.boundDirs), p.storeDirs...) {
		if err := removeStoreTree(d); err != nil {
			return err
		}
	}
	for _, m := range p.markers {
		if err := os.Remove(m); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", m, err)
		}
	}
	for _, d := range p.keptDirs {
		fmt.Printf("kept %s: not a version sideshow can show it installed\n", d)
	}
	if p.all {
		present, err := checkCurrent(p.packDir)
		if err != nil {
			return err
		}
		if present {
			if err := os.Remove(filepath.Join(p.packDir, "current")); err != nil {
				return fmt.Errorf("remove the current link: %w", err)
			}
		}
		// Only an empty folder goes.
		for _, d := range []string{p.packDir, p.boundParent()} {
			if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fmt.Printf("kept %s: %v\n", d, err)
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

// removeStoreTree unlocks and removes one tree sideshow wrote, checking it
// again first.
func removeStoreTree(dir string) error {
	if err := pack.CheckInStore(dir); err != nil {
		return err
	}
	if err := pack.CheckTreeUnprotected(dir); err != nil {
		return err
	}
	if err := pack.UnfreezeDirs(dir); err != nil {
		return fmt.Errorf("unlock %s: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	return nil
}
