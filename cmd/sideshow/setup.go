package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/enable"
	"github.com/ArcavenAE/sideshow/internal/ledger"
	"github.com/ArcavenAE/sideshow/internal/lockfile"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/release"
)

const setupUsage = "usage: sideshow setup [--repo <path>] [--from <pack>=<path>]... [--dry-run] [--allow-outside <path>]..."

type setupOptions struct {
	repoDir      string
	from         map[string]string
	dryRun       bool
	allowOutside []string
}

// setupStep is what setup decided to do for one declared pack.
type setupStep struct {
	name string
	want lockfile.Pack
	// install is nil when the version is already in the store.
	install     *pack.InstallOptions
	installFrom string
	enable      bool
	notes       []string
}

func parseSetupArgs(args []string) (*setupOptions, error) {
	repoDir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolve working directory: %w", err)
	}
	opts := &setupOptions{repoDir: repoDir, from: map[string]string{}}
	for i := 0; i < len(args); i++ {
		if v, next, ok, err := allowOutsideArg(args, i); ok {
			if err != nil {
				return nil, err
			}
			opts.allowOutside, i = append(opts.allowOutside, v), next
			continue
		}
		switch args[i] {
		case "--repo":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--repo requires a path")
			}
			i++
			opts.repoDir = args[i]
		case "--from":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--from requires <pack>=<path>")
			}
			i++
			name, path, ok := strings.Cut(args[i], "=")
			if !ok || name == "" || path == "" {
				return nil, fmt.Errorf("--from requires <pack>=<path>, got %q", args[i])
			}
			opts.from[name] = path
		case "--dry-run":
			opts.dryRun = true
		default:
			return nil, fmt.Errorf("unknown argument: %s\n%s", args[i], setupUsage)
		}
	}
	if opts.repoDir, err = filepath.Abs(opts.repoDir); err != nil {
		return nil, fmt.Errorf("resolve repo dir: %w", err)
	}
	return opts, nil
}

// runSetup brings this machine up to what the repo's sideshow.lock declares.
// Every pack is checked before any is installed or enabled, so a refusal
// leaves the store and the repo as they were. It writes no Claude Code
// permissions and never activates a persona.
func runSetup(args []string) error {
	opts, err := parseSetupArgs(args)
	if err != nil {
		return err
	}
	lock, err := lockfile.Load(filepath.Join(opts.repoDir, lockfile.Name))
	if err != nil {
		return err
	}
	for name := range opts.from {
		if _, ok := lock.Packs[name]; !ok {
			return fmt.Errorf("--from names %q, which %s does not declare", name, lockfile.Name)
		}
	}

	var cleanups []func()
	defer func() {
		for _, c := range cleanups {
			c()
		}
	}()

	led, err := ledger.Load(ledger.Path())
	if err != nil {
		return err
	}

	// Checks that cover the whole lock, before any pack is planned.
	if err := pack.CheckRegistry(); err != nil {
		return fmt.Errorf("setup changed nothing:\n%w", err)
	}
	if _, err := pack.LoadRegistry(); err != nil {
		return fmt.Errorf("setup changed nothing:\n%w", err)
	}
	var activating []string
	for _, name := range lock.Names() {
		if lock.Packs[name].ActivationRequired {
			activating = append(activating, name)
		}
	}
	if len(activating) > 1 {
		return fmt.Errorf("setup changed nothing:\nonly one pack in a repo can be enabled, since each sets CLAUDE_PLUGIN_ROOT; %s asks for activation of %s",
			lockfile.Name, strings.Join(activating, ", "))
	}

	var steps []setupStep
	var refusals []string
	for _, name := range lock.Names() {
		step, cleanup, err := planSetup(name, lock.Packs[name], opts, led)
		if cleanup != nil {
			cleanups = append(cleanups, cleanup)
		}
		if err != nil {
			refusals = append(refusals, err.Error())
			continue
		}
		steps = append(steps, step)
	}
	if len(refusals) > 0 {
		return fmt.Errorf("setup changed nothing:\n%s", strings.Join(refusals, "\n"))
	}

	for _, s := range steps {
		if err := applySetup(s, opts); err != nil {
			return fmt.Errorf("%s: %w (earlier packs stay set up; re-run setup after fixing this)", s.name, err)
		}
	}
	return nil
}

func planSetup(name string, want lockfile.Pack, opts *setupOptions, led *ledger.Ledger) (setupStep, func(), error) {
	step := setupStep{name: name, want: want}
	installed, _, err := pack.InstalledVersions(name)
	if err != nil && !os.IsNotExist(err) {
		return step, nil, fmt.Errorf("%s: read the store: %w", name, err)
	}
	// Before anything is written: the folders this run would fill or replace.
	var writes []string
	if !slices.Contains(installed, want.Version) {
		writes = append(writes, filepath.Join(pack.PacksDir(), name, want.Version))
	}
	if want.ActivationRequired && led.RepoRow(opts.repoDir, name) == nil {
		writes = append(writes, bindings.BoundVariantDir(name, want.Version))
	}
	for _, dir := range writes {
		if err := pack.CheckInStore(dir); err != nil {
			return step, nil, fmt.Errorf("%s: %w", name, err)
		}
	}

	if want.ActivationRequired {
		switch row := led.RepoRow(opts.repoDir, name); {
		case row == nil:
			step.enable = true
		case row.Version == want.Version && row.SettingsScope != string(bindings.ScopeLocal):
			return step, nil, fmt.Errorf(
				"%s %s is enabled here at scope %s, and setup enables at scope local; run 'sideshow disable %s' here, then 'sideshow setup' again",
				name, row.Version, row.SettingsScope, name)
		case row.Version == want.Version:
			missing, err := enable.MissingFromRepo(opts.repoDir, name, *row)
			if err != nil {
				return step, nil, err
			}
			if len(missing) > 0 {
				return step, nil, fmt.Errorf(
					"%s %s is recorded as enabled here, but %d recorded item(s) are missing from this repo, for example %s; run 'sideshow disable %s' here, then 'sideshow setup' again",
					name, row.Version, len(missing), missing[0], name)
			}
		default:
			return step, nil, fmt.Errorf(
				"%s %s is enabled in this repo, but %s pins %s; run 'sideshow disable %s' here, then 'sideshow setup' again",
				name, row.Version, lockfile.Name, want.Version, name)
		}
	}

	unfinished, err := pack.InstallUnfinished(name, want.Version)
	if err != nil {
		return step, nil, err
	}
	from := opts.from[name]
	if unfinished {
		source := from
		if source == "" {
			source = "<release folder>"
		}
		return step, nil, fmt.Errorf(
			"an earlier install of %s %s did not finish, or is still running. Write over it with 'sideshow install %s --from %s --force', then run 'sideshow setup' again",
			name, want.Version, name, source)
	}
	if slices.Contains(installed, want.Version) {
		if step.enable {
			dir := filepath.Join(pack.PacksDir(), name, want.Version)
			if err := checkCanEnable(opts, name, want.Version, dir, dir); err != nil {
				return step, nil, err
			}
		}
		note, err := checkInstalledPin(name, want)
		if err != nil {
			return step, nil, err
		}
		if note != "" {
			step.notes = append(step.notes, note)
		}
		return step, nil, nil
	}

	if from == "" {
		return step, nil, fmt.Errorf(
			"%s %s is not installed. Download its release, then run 'sideshow setup --from %s=<release folder>':\n"+
				"  gh release download %s-v%s -R ArcavenAE/sideshow-packs -D <release folder>",
			name, want.Version, name, name, want.Version)
	}

	step.installFrom = from
	step.install = &pack.InstallOptions{Activate: false}
	var cleanup func()
	if _, _, ok := release.Locate(from); ok {
		verifier, err := installVerifier()
		if err != nil {
			return step, nil, err
		}
		res, err := release.Verify(from, name, verifier, release.Options{SHA256: want.SHA256})
		if err != nil {
			return step, nil, fmt.Errorf("refusing %s: %w", from, err)
		}
		cleanup = res.Cleanup
		step.notes = append(step.notes, res.Warnings...)
		step.installFrom = res.Root
		step.install.TarballSHA256 = res.TarballSHA256
		step.install.Verified = true
	} else if want.SHA256 != "" {
		return step, nil, fmt.Errorf("%s: %s pins a sha256, which only a signed release can satisfy; %s is not one", name, lockfile.Name, from)
	}

	// A library stamps its own version and has checks of its own, so setup
	// cannot say ahead of time what installing one would publish.
	if pack.IsLibrary(step.installFrom) {
		return step, cleanup, fmt.Errorf("%s: %s is a library, and setup does not install libraries; use 'sideshow install %s --from %s'", name, from, name, from)
	}
	if got := pack.DetectVersion(step.installFrom); got != want.Version {
		return step, cleanup, fmt.Errorf("%s: %s pins %s, but %s holds %s", name, lockfile.Name, want.Version, from, got)
	}
	if err := pack.CheckSource(name, step.installFrom); err != nil {
		return step, cleanup, fmt.Errorf("%s: %w", name, err)
	}
	if step.enable {
		if err := checkCanEnable(opts, name, want.Version, step.installFrom, from); err != nil {
			return step, cleanup, err
		}
	}
	return step, cleanup, nil
}

// checkCanEnable runs enable's own checks before anything is written.
func checkCanEnable(opts *setupOptions, name, version, root, shown string) error {
	if !bindings.IsPluginLayout(root) {
		return fmt.Errorf("%s: %s asks for activation, but %s is not a plugin-layout pack, which enable needs", name, lockfile.Name, shown)
	}
	installed, err := pack.OnDisk(filepath.Join(pack.PacksDir(), name, version))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := enable.Preflight(enable.Options{
		InstalledRoot:  installed,
		NoOverrideFlag: true,
		Pack:           name,
		Version:        version,
		RepoDir:        opts.repoDir,
		AllowOutside:   opts.allowOutside,
	}, root); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// checkInstalledPin compares the pin with what the registry recorded. The
// registry keeps a digest for one version per pack, so the note says when
// there is nothing to compare.
func checkInstalledPin(name string, want lockfile.Pack) (string, error) {
	if want.SHA256 == "" {
		return "", nil
	}
	packs, err := pack.List()
	if err != nil {
		return "", fmt.Errorf("%s: read the registry: %w", name, err)
	}
	for _, p := range packs {
		if p.Name == name && p.Version == want.Version && p.TarballSHA256 != "" {
			if p.TarballSHA256 != want.SHA256 {
				return "", fmt.Errorf("%s %s was installed from sha256 %s, but %s pins %s",
					name, want.Version, p.TarballSHA256, lockfile.Name, want.SHA256)
			}
			return "", nil
		}
	}
	return fmt.Sprintf("sha256 pin not re-checked: the store records no digest for installed %s %s", name, want.Version), nil
}

func applySetup(s setupStep, opts *setupOptions) error {
	for _, n := range s.notes {
		fmt.Printf("note: %s\n", n)
	}
	if opts.dryRun {
		if s.install != nil {
			fmt.Printf("would install %s %s\n", s.name, s.want.Version)
		}
		if s.enable {
			fmt.Printf("would enable %s %s in %s (writing can still fail on the real run)\n", s.name, s.want.Version, opts.repoDir)
		}
		if s.install == nil && !s.enable {
			fmt.Printf("%s %s: nothing to do\n", s.name, s.want.Version)
		}
		return nil
	}

	if s.install != nil {
		if err := pack.Install(s.name, s.installFrom, *s.install); err != nil {
			return err
		}
	}
	switch {
	case s.enable:
		if err := enable.Enable(enable.Options{
			Pack:         s.name,
			Version:      s.want.Version,
			RepoDir:      opts.repoDir,
			AllowOutside: opts.allowOutside,
		}); err != nil {
			return err
		}
		fmt.Printf("To make its agent the repo default, run: sideshow activate %s\n", s.name)
	case s.want.ActivationRequired:
		fmt.Printf("%s %s is already enabled in this repo\n", s.name, s.want.Version)
	default:
		fmt.Printf("%s %s is installed; %s asks for no activation\n", s.name, s.want.Version, lockfile.Name)
	}
	return nil
}
