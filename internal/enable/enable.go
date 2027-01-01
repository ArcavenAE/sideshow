// Package enable implements the per-repo activation verbs
// (aae-orc-d3nq.7): Enable materializes a plugin-shaped pack's
// binding set into one repo per the unshaping spec and records the
// exact removal set in the repo-bindings ledger; Disable replays that
// record in reverse. No harness plugin state of any kind is written
// on this channel (finding-094): registration is the repo settings
// chain, the identity lives only in sideshow's own ledger.
package enable

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/coexistcheck"
	"github.com/ArcavenAE/sideshow/internal/factoryguard"
	"github.com/ArcavenAE/sideshow/internal/foreign"
	"github.com/ArcavenAE/sideshow/internal/ledger"
	"github.com/ArcavenAE/sideshow/internal/pack"
)

// Options configures Enable and Disable.
type Options struct {
	// AllowOutside names paths outside the repo that may be written.
	AllowOutside []string
	RepoDir      string
	Pack         string
	Version      string // "" resolves the registered version
	Scope        bindings.RepoScope
	LedgerPath   string // "" means ledger.Path()
	ConfigDir    string // "" means foreign.ConfigDir()
	// OverrideStaleLock permits proceeding past an EXPIRED factory
	// lock and the soft in-flight signals. Hard signals never pass.
	OverrideStaleLock bool
	// NoOverrideFlag leaves the flag out of a refusal, for a caller that
	// does not take it.
	NoOverrideFlag bool
	// InstalledRoot is where Preflight's pack will be once installed; set, it
	// also has the settings merge checked against that path.
	InstalledRoot string
	// StoreRoot, Prefix, and BoundDir are resolved from the
	// registry/activation and the sideshow data dir when empty; tests
	// inject them.
	StoreRoot string
	Prefix    string
	BoundDir  string
	Now       time.Time
}

func (o *Options) normalize() error {
	if o.Scope == "" {
		o.Scope = bindings.ScopeLocal
	}
	if o.Scope != bindings.ScopeLocal && o.Scope != bindings.ScopeProject {
		return fmt.Errorf("unknown scope %q (want local or project); user scope is not a thing on this channel — a per-repo-required pack never activates machine-wide", o.Scope)
	}
	if o.LedgerPath == "" {
		o.LedgerPath = ledger.Path()
	}
	if o.ConfigDir == "" {
		o.ConfigDir = foreign.ConfigDir()
	}
	if o.Now.IsZero() {
		o.Now = time.Now().UTC()
	}
	abs, err := filepath.Abs(o.RepoDir)
	if err != nil {
		return fmt.Errorf("resolve repo dir: %w", err)
	}
	o.RepoDir = abs
	return nil
}

// settingsFile returns the repo settings path for the scope: local
// stays out of history (the ratified default), project is the
// committed file.
func settingsFile(repoDir string, scope bindings.RepoScope) string {
	name := "settings.local.json"
	if scope == bindings.ScopeProject {
		name = "settings.json"
	}
	return filepath.Join(repoDir, ".claude", name)
}

// checkOwnLocalSettings refuses local settings that lead to the committed
// settings, which would put this machine's paths in history. A link elsewhere
// is the destination check's business.
func checkOwnLocalSettings(repoDir string) error {
	local := settingsFile(repoDir, bindings.ScopeLocal)
	committed := settingsFile(repoDir, bindings.ScopeProject)
	refused := fmt.Errorf("%s must be its own file, not a link or another name for %s", local, committed)
	if l, err := os.Stat(local); err == nil {
		if c, err := os.Stat(committed); err == nil && os.SameFile(l, c) {
			return refused
		}
	}
	// A link whose target does not exist yet would create the committed file.
	next := local
	for range 16 {
		target, err := os.Readlink(next)
		if err != nil {
			return nil
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(next), target)
		}
		next = filepath.Clean(target)
		if next == committed {
			return refused
		}
	}
	return nil
}

// checkUntrackedLocalSettings refuses local settings that git tracks, and a
// checkout where git cannot say. With no .git above there is no checkout to
// commit them to.
func checkUntrackedLocalSettings(repoDir string) error {
	local := settingsFile(repoDir, bindings.ScopeLocal)
	real, err := filepath.EvalSymlinks(local)
	if err != nil {
		real = local
	}
	// git needs a folder that exists to start from; the file may be tracked
	// while its folder is not in the working tree.
	dir := filepath.Dir(real)
	for dir != filepath.Dir(dir) {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		dir = filepath.Dir(dir)
	}
	rel, err := filepath.Rel(dir, real)
	if err != nil {
		return fmt.Errorf("cannot tell whether git tracks %s: %w", local, err)
	}
	// Where the folder is on disk decides which checkout it is in.
	onDisk, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("cannot tell whether git tracks %s: %w", local, err)
	}
	if !inCheckout(onDisk) {
		return nil
	}
	cmd := exec.Command("git", "-C", onDisk, "--literal-pathspecs", "ls-files", "--", rel)
	// An inherited GIT_DIR or index would answer for another repo.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// git answers with an exit of 0, and lists the path when it tracks it.
	listed, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("cannot tell whether git tracks %s (%w); make 'git -C %s ls-files' work, then run this again", local, err, onDisk)
	}
	if len(listed) > 0 {
		return fmt.Errorf("%s is tracked by git, so this machine's paths would be committed; run 'git rm --cached %s', add it to .gitignore, then run this again", local, filepath.Join(onDisk, rel))
	}
	return nil
}

// inCheckout reports whether dir or a folder above it holds a .git entry.
func inCheckout(dir string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// Enable activates a pack in one repo. The pipeline: activation gate,
// coexist-check preflight, bound-variant render, materialization,
// compat symlink, env shim, hook-chain merge, verification, ledger
// row. Any failure rolls back everything already written.
func Enable(opts Options) error {
	if err := opts.normalize(); err != nil {
		return err
	}
	unlock, err := pack.LockStore()
	if err != nil {
		return err
	}
	defer unlock()

	storeRoot, prefix, perRepoRequired, err := resolveStore(&opts)
	if err != nil {
		return err
	}
	if !perRepoRequired {
		fmt.Printf("note: %s does not declare per_repo_required; per-repo enable proceeds anyway\n", opts.Pack)
	}

	checked, err := preflight(opts, storeRoot, prefix, perRepoRequired)
	if err != nil {
		return err
	}
	inv, platform, entries := checked.inv, checked.platform, checked.entries

	// Render the bound variant (transforms, .51) and materialize from
	// it (.48), then the compat symlink (.58).
	boundDir := opts.BoundDir
	if boundDir == "" {
		boundDir = bindings.BoundVariantDir(opts.Pack, filepath.Base(storeRoot))
	}
	boundInv, err := bindings.RenderBoundVariant(storeRoot, inv, opts.Pack, prefix, boundDir)
	if err != nil {
		return err
	}
	materializeFrom := boundDir

	target := bindings.RepoTarget{RepoDir: opts.RepoDir, Scope: opts.Scope}
	var artifacts []bindings.RepoArtifact
	rollback := func() {
		if _, rmErr := bindings.RemoveRepoArtifacts(target, artifacts); rmErr != nil {
			fmt.Fprintf(os.Stderr, "warning: rollback: %v\n", rmErr)
		}
	}

	arts, err := bindings.MaterializeRepo(materializeFrom, boundInv, target)
	artifacts = append(artifacts, arts...)
	if err != nil {
		rollback()
		return err
	}
	compat, err := bindings.MaterializeCompatSymlink(storeRoot, target, opts.Pack)
	artifacts = append(artifacts, compat...)
	if err != nil {
		rollback()
		return err
	}

	settings := settingsFile(opts.RepoDir, opts.Scope)
	// The original bytes, read once before the first writer touches the
	// file (aae-orc-gf80m). Nil means the file did not exist.
	originalSettings, readOrigErr := os.ReadFile(settings)
	if readOrigErr != nil && !os.IsNotExist(readOrigErr) {
		rollback()
		return fmt.Errorf("read settings %s: %w", settings, readOrigErr)
	}
	created, err := bindings.MergeEnvShim(settings, "CLAUDE_PLUGIN_ROOT", storeRoot)
	if err != nil {
		rollback()
		return err
	}
	unwindShim := func() {
		if _, rmErr := bindings.RemoveEnvShim(settings, "CLAUDE_PLUGIN_ROOT", storeRoot); rmErr != nil {
			fmt.Fprintf(os.Stderr, "warning: rollback env shim: %v\n", rmErr)
		}
		if created {
			_ = os.Remove(settings)
		}
	}

	if _, err := bindings.MergeHookChain(settings, opts.Pack, entries); err != nil {
		unwindShim()
		rollback()
		return err
	}
	// Rule 4: refuse success if the post-write chain is short of the
	// declared event set.
	if err := bindings.VerifyHookChain(settings, opts.Pack, entries); err != nil {
		if _, rmErr := bindings.RemoveHookChain(settings, opts.Pack); rmErr != nil {
			fmt.Fprintf(os.Stderr, "warning: rollback hook chain: %v\n", rmErr)
		}
		unwindShim()
		rollback()
		return err
	}

	led, err := ledger.Load(opts.LedgerPath)
	if err != nil {
		return err
	}
	row := ledger.Row{
		Version:       filepath.Base(storeRoot),
		StorePath:     storeRoot,
		Channel:       "sideshow-native",
		Platform:      platform,
		SettingsScope: string(opts.Scope),
		EnabledAt:     opts.Now.Format(time.RFC3339),
		Artifacts:     artifactStrings(artifacts, created),
		Selection:     "full",
	}
	sidecar := ""
	if !created {
		// Keep the original bytes and the sha of what enable left, so
		// disable can hand the file back unchanged.
		enabled, err := os.ReadFile(settings)
		if err != nil {
			return fmt.Errorf("read settings %s: %w", settings, err)
		}
		sidecar = sidecarName(opts.RepoDir, opts.Pack, string(opts.Scope))
		if err := writeSidecar(opts.LedgerPath, sidecar, sha256Hex(enabled), originalSettings); err != nil {
			return err
		}
	}
	if err := led.SetRow(opts.RepoDir, opts.Pack, row); err != nil {
		removeSidecar(opts.LedgerPath, sidecar)
		return err
	}
	if err := led.Save(opts.LedgerPath); err != nil {
		removeSidecar(opts.LedgerPath, sidecar)
		return err
	}

	fmt.Printf("enabled %s %s in %s (scope %s, platform %s): %d artifacts, %d hook events\n",
		opts.Pack, row.Version, opts.RepoDir, opts.Scope, platform, len(artifacts), len(entries))
	return nil
}

type preflightResult struct {
	inv      *bindings.PluginInventory
	platform string
	entries  []bindings.HookEntry
}

// Preflight runs every check Enable makes before it writes, against a pack root
// that need not be installed yet. It writes nothing.
func Preflight(opts Options, root string) error {
	if err := opts.normalize(); err != nil {
		return err
	}
	act, err := pack.LoadActivation(root)
	if err != nil {
		return fmt.Errorf("activation unreadable for %s: %w", opts.Pack, err)
	}
	if _, err := preflight(opts, root, act.Prefix(opts.Pack), act != nil && act.PerRepoRequired); err != nil {
		return err
	}
	if opts.InstalledRoot == "" {
		return nil
	}
	return bindings.CheckEnvShim(settingsFile(opts.RepoDir, opts.Scope), "CLAUDE_PLUGIN_ROOT", opts.InstalledRoot)
}

func preflight(opts Options, storeRoot, prefix string, perRepoRequired bool) (preflightResult, error) {
	var none preflightResult
	inv, err := bindings.DiscoverPluginLayout(pack.InstalledPack{Name: opts.Pack, Version: opts.Version, Path: storeRoot})
	if err != nil {
		return none, err
	}

	// Before anything is written, in the repo or the store.
	destinations, err := enableDestinations(opts, inv, prefix)
	if err != nil {
		return none, err
	}
	if err := checkInside(opts.RepoDir, opts.AllowOutside, destinations...); err != nil {
		return none, err
	}
	if opts.Scope == bindings.ScopeLocal {
		if err := checkOwnLocalSettings(opts.RepoDir); err != nil {
			return none, err
		}
		if err := checkUntrackedLocalSettings(opts.RepoDir); err != nil {
			return none, err
		}
	}

	// Preflight: refuse on any ERROR; soft factory signals pass only
	// under the explicit override.
	report, err := coexistcheck.Run(coexistcheck.Options{
		RepoDir:         opts.RepoDir,
		Pack:            opts.Pack,
		Prefix:          prefix,
		StoreRoot:       storeRoot,
		Inventory:       inv,
		ConfigDir:       opts.ConfigDir,
		LedgerPath:      opts.LedgerPath,
		PerRepoRequired: perRepoRequired,
		Now:             opts.Now,
	})
	if err != nil {
		return none, err
	}
	guard := factoryguard.CheckRepo(opts.RepoDir, opts.Now)
	if guard.HardRefusal() {
		return none, fmt.Errorf("enable refused:\n%s", guard.Refusal())
	}
	if guard.InFlight() && !opts.OverrideStaleLock {
		if opts.NoOverrideFlag {
			return none, fmt.Errorf("enable refused:\n%s", guard.Refusal())
		}
		return none, fmt.Errorf("enable refused (pass --override-stale-lock to proceed past these):\n%s", guard.Refusal())
	}
	if report.Refuse() {
		var lines []string
		for _, r := range report.Results {
			if r.Severity == foreign.Error && r.Check != 2 {
				lines = append(lines, fmt.Sprintf("[%d %s] %s", r.Check, r.Name, r.Detail))
			}
		}
		if len(lines) > 0 {
			// An earlier enable of this pack in this repo leaves a ledger
			// row; when the repo was deleted or reset without disable, the
			// checks below describe that row, not this repo (aae-orc-v0i1i).
			if led, ledErr := ledger.Load(opts.LedgerPath); ledErr == nil {
				if row := led.RepoRow(opts.RepoDir, opts.Pack); row != nil {
					lines = append([]string{fmt.Sprintf(
						"the ledger row from an earlier enable of %s %s here (%s) is still present, so the checks below describe that enable, not this repo; run 'sideshow disable %s' in this repo to clear the row, then enable again",
						opts.Pack, row.Version, row.EnabledAt, opts.Pack)}, lines...)
				}
			}
			return none, fmt.Errorf("enable refused by coexist-check:\n%s", strings.Join(lines, "\n"))
		}
	}

	platform, err := detectPlatform()
	if err != nil {
		return none, err
	}
	entries, err := hookEntries(storeRoot, platform)
	if err != nil {
		return none, err
	}
	if err := verifyDispatcher(storeRoot, platform); err != nil {
		return none, err
	}

	return preflightResult{inv: inv, platform: platform, entries: entries}, nil
}

// Disable reverses an enable exactly: hook chain unmerge, env shim
// removal, artifact replay in reverse, ledger row deletion. The
// running-factory guard applies the same way; class-1 state is never
// touched.
func Disable(opts Options) error {
	if err := opts.normalize(); err != nil {
		return err
	}
	led, err := ledger.Load(opts.LedgerPath)
	if err != nil {
		return err
	}
	row := led.RepoRow(opts.RepoDir, opts.Pack)
	if row == nil {
		return fmt.Errorf("%s is not enabled in %s (no ledger row)", opts.Pack, opts.RepoDir)
	}

	guard := factoryguard.CheckRepo(opts.RepoDir, opts.Now)
	if guard.HardRefusal() {
		return fmt.Errorf("disable refused:\n%s", guard.Refusal())
	}
	if guard.InFlight() && !opts.OverrideStaleLock {
		return fmt.Errorf("disable refused (pass --override-stale-lock to proceed past these):\n%s", guard.Refusal())
	}

	// Validate every recorded artifact before any write: a row disable
	// would refuse must leave the settings file, the artifacts, the
	// sidecar and the row as they were (sideshow#160).
	arts, removeSettingsFile := parseArtifactStrings(row.Artifacts)
	target := bindings.RepoTarget{RepoDir: opts.RepoDir, Scope: bindings.RepoScope(row.SettingsScope)}
	if err := bindings.PreflightRepoArtifacts(target, arts); err != nil {
		return err
	}

	settings := settingsFile(opts.RepoDir, bindings.RepoScope(row.SettingsScope))
	// Every path is checked before the first removal, so a refused disable
	// keeps its row and a later one can be given --allow-outside.
	// A repo folder that is gone holds nothing to check, and disable is how
	// its row is retired.
	if _, statErr := os.Stat(opts.RepoDir); !errors.Is(statErr, fs.ErrNotExist) {
		if err := checkInside(opts.RepoDir, opts.AllowOutside, removalPaths(opts.RepoDir, settings, arts)...); err != nil {
			return err
		}
	}
	// The hook chain is removed before the env shim, so a settings file
	// the shim removal would refuse must be refused before either runs.
	if err := bindings.PreflightSettingsShape(settings); err != nil {
		return err
	}
	// The file as disable found it, hashed before any removal rewrites
	// it, to compare with the sha enable recorded (aae-orc-gf80m).
	beforeSHA := ""
	if data, readErr := os.ReadFile(settings); readErr == nil {
		beforeSHA = sha256Hex(data)
	}
	hooksRemoved, err := bindings.RemoveHookChain(settings, opts.Pack)
	if err != nil {
		return err
	}
	shimRemoved, err := bindings.RemoveEnvShim(settings, "CLAUDE_PLUGIN_ROOT", row.StorePath)
	if err != nil {
		return err
	}
	// Rows of a kind this build does not know are skipped by removal and
	// stay in the ledger (sideshow#171).
	var unknown []bindings.RepoArtifact
	for _, a := range arts {
		if !bindings.KnownArtifactKind(a.Kind) {
			unknown = append(unknown, a)
		}
	}

	removed, err := bindings.RemoveRepoArtifacts(target, arts)
	if err != nil {
		return err
	}
	if removeSettingsFile {
		if data, readErr := os.ReadFile(settings); readErr == nil && strings.TrimSpace(string(data)) == "{}" {
			if rmErr := os.Remove(settings); rmErr == nil {
				// The settings file was the last thing in a directory
				// enable created, which the pass above had to skip as
				// non-empty (aae-orc-iimrw). Offer each recorded
				// parent dir again; a non-empty one stays.
				var dirs []bindings.RepoArtifact
				for _, a := range arts {
					if a.Kind == bindings.ArtifactParentDir {
						dirs = append(dirs, a)
					}
				}
				more, rmDirErr := bindings.RemoveRepoArtifacts(target, dirs)
				if rmDirErr != nil {
					return rmDirErr
				}
				removed += more
			}
		}
	}

	sidecar := sidecarName(opts.RepoDir, opts.Pack, row.SettingsScope)
	if row.SettingsRestoredSHA == "" {
		restoreOriginalSettings(opts.LedgerPath, settings, sidecar, beforeSHA, removeSettingsFile)
	} else {
		// An earlier incomplete pass already restored the file and
		// recorded what it left. The restore never runs twice; say only
		// what is true now.
		removeSidecar(opts.LedgerPath, sidecar)
		switch {
		case hooksRemoved > 0 || shimRemoved:
			fmt.Printf("note: %s has no record of its original bytes (an earlier disable pass used it); disable removed exactly what enable added and rewrote the file in canonical form\n", settings)
		case beforeSHA != "" && beforeSHA != row.SettingsRestoredSHA:
			fmt.Printf("note: %s changed since the earlier disable pass; left as it is\n", settings)
		}
	}

	if len(unknown) > 0 {
		// Keep every unknown row, and every known row whose path is still
		// on disk (a parent dir the unknown path sits in), in ledger order,
		// so a later disable removes them.
		kept := *row
		kept.Artifacts = nil
		for _, s := range row.Artifacts {
			kind, path, ok := strings.Cut(s, ":")
			if !ok {
				continue
			}
			if kind == "settings-file-created" {
				if _, statErr := os.Lstat(settings); statErr == nil {
					kept.Artifacts = append(kept.Artifacts, s)
				}
				continue
			}
			if !bindings.KnownArtifactKind(kind) {
				kept.Artifacts = append(kept.Artifacts, s)
				continue
			}
			if _, statErr := os.Lstat(filepath.Join(opts.RepoDir, filepath.FromSlash(path))); statErr == nil {
				kept.Artifacts = append(kept.Artifacts, s)
			}
		}
		kept.SettingsRestoredSHA = ""
		if data, readErr := os.ReadFile(settings); readErr == nil {
			kept.SettingsRestoredSHA = sha256Hex(data)
		}
		desc := make([]string, 0, len(unknown))
		for _, a := range unknown {
			desc = append(desc, a.Kind+" "+a.Path)
		}
		if err := led.SetRow(opts.RepoDir, opts.Pack, kept); err != nil {
			return err
		}
		if err := led.Save(opts.LedgerPath); err != nil {
			return err
		}
		return fmt.Errorf("disable incomplete: %d artifacts of kinds this build does not know (%s); upgrade sideshow and run disable again", len(unknown), strings.Join(desc, ", "))
	}

	led.DeleteRow(opts.RepoDir, opts.Pack)
	if err := led.Save(opts.LedgerPath); err != nil {
		return err
	}
	fmt.Printf("disabled %s in %s: %d artifacts removed\n", opts.Pack, opts.RepoDir, removed)
	return nil
}

// resolveStore fills StoreRoot/Prefix from the pack registry and
// activation contract when not injected.
func resolveStore(opts *Options) (storeRoot, prefix string, perRepoRequired bool, err error) {
	if opts.StoreRoot != "" {
		prefix = opts.Prefix
		if prefix == "" {
			prefix = opts.Pack
		}
		return opts.StoreRoot, prefix, true, nil
	}
	// An explicit @version selects any installed version from the store,
	// the same source `sideshow list` reads. The registry holds one row
	// per pack (the active version), so resolving a pin through it made
	// every other installed version unreachable (aae-orc-15rhc).
	if opts.Version != "" {
		versions, _, vErr := pack.InstalledVersions(opts.Pack)
		for _, v := range versions {
			if v == opts.Version {
				return storeVersion(opts, filepath.Join(pack.PacksDir(), opts.Pack, v), v)
			}
		}
		installed := "none"
		if vErr == nil && len(versions) > 0 {
			installed = strings.Join(versions, ", ")
		}
		return "", "", false, fmt.Errorf("pack %s@%s is not installed (installed versions: %s)", opts.Pack, opts.Version, installed)
	}

	// No version: the registry-active version, as before.
	packs, err := pack.List()
	if err != nil {
		return "", "", false, err
	}
	for _, p := range packs {
		if p.Name == opts.Pack {
			return storeVersion(opts, p.Path, p.Version)
		}
	}
	return "", "", false, fmt.Errorf("pack %s is not installed", opts.Pack)
}

// storeVersion resolves one installed version's store root and reads its
// activation contract from that version's own pack.yaml.
func storeVersion(opts *Options, path, version string) (storeRoot, prefix string, perRepoRequired bool, err error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", false, fmt.Errorf("resolve store path: %w", err)
	}
	act, actErr := pack.LoadActivation(resolved)
	if actErr != nil {
		return "", "", false, fmt.Errorf("activation unreadable for %s@%s: %w", opts.Pack, version, actErr)
	}
	opts.Version = version
	return resolved, act.Prefix(opts.Pack), act != nil && act.PerRepoRequired, nil
}

// detectPlatform mirrors upstream's detect-platform contract: five
// canonical tuples.
func detectPlatform() (string, error) {
	key := runtime.GOOS + "/" + runtime.GOARCH
	m := map[string]string{
		"darwin/arm64":  "darwin-arm64",
		"darwin/amd64":  "darwin-x64",
		"linux/arm64":   "linux-arm64",
		"linux/amd64":   "linux-x64",
		"windows/amd64": "windows-x64",
	}
	p, ok := m[key]
	if !ok {
		return "", fmt.Errorf("no canonical platform tuple for %s (upstream supports darwin-arm64, darwin-x64, linux-arm64, linux-x64, windows-x64)", key)
	}
	return p, nil
}

// verifyDispatcher mirrors apply-platform.sh's binary check (exit
// codes 2/3): present and executable at the platform path.
func verifyDispatcher(storeRoot, platform string) error {
	name := "factory-dispatcher"
	if strings.HasPrefix(platform, "windows") {
		name += ".exe"
	}
	path := filepath.Join(storeRoot, "hooks", "dispatcher", "bin", platform, name)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("dispatcher binary missing at %s (zero-hooks trap: enable refuses rather than registering hooks that silently do nothing)", path)
	}
	if info.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("dispatcher %s is present but not executable", path)
	}
	return nil
}

// hookEntries derives the settings hook chain from the pack's
// platform template. Ratified D5: our channel wires all 12 events the
// pack registers — the template's 10 plus PreCompact/PostCompact,
// which upstream registers but never wired (the dead-hooks defect);
// on this channel they point at the same dispatcher. Docs distinguish
// "registered" from "verified firing".
func hookEntries(storeRoot, platform string) ([]bindings.HookEntry, error) {
	tmplPath := filepath.Join(storeRoot, "hooks", "hooks.json."+platform)
	data, err := os.ReadFile(tmplPath)
	if err != nil {
		return nil, fmt.Errorf("platform hook template: %w", err)
	}
	var tmpl struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
				Once    bool   `json:"once"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &tmpl); err != nil {
		return nil, fmt.Errorf("parse %s: %w", tmplPath, err)
	}

	belt := bindings.InlineEnvBelt("CLAUDE_PLUGIN_ROOT", storeRoot)
	var entries []bindings.HookEntry
	var dispatcherCmd bindings.HookEntry
	for event, groups := range tmpl.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				cmd := strings.ReplaceAll(h.Command, "${CLAUDE_PLUGIN_ROOT}", storeRoot)
				e := bindings.HookEntry{Event: event, Command: belt + cmd, Timeout: h.Timeout, Once: h.Once}
				entries = append(entries, e)
				dispatcherCmd = e
			}
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("platform template %s declares no hooks", tmplPath)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Event] = true
	}
	for _, extra := range []string{"PreCompact", "PostCompact"} {
		if !seen[extra] {
			entries = append(entries, bindings.HookEntry{
				Event: extra, Command: dispatcherCmd.Command, Timeout: dispatcherCmd.Timeout,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Event < entries[j].Event })
	return entries, nil
}

// artifactStrings encodes the removal set for the ledger row:
// kind-tagged strings plus the env-shim record (and whether the
// settings file itself was created by enable).
func artifactStrings(arts []bindings.RepoArtifact, settingsCreated bool) []string {
	out := make([]string, 0, len(arts)+1)
	for _, a := range arts {
		out = append(out, a.Kind+":"+a.Path)
	}
	if settingsCreated {
		out = append(out, "settings-file-created:")
	}
	return out
}

func parseArtifactStrings(rows []string) ([]bindings.RepoArtifact, bool) {
	var arts []bindings.RepoArtifact
	settingsCreated := false
	for _, s := range rows {
		kind, path, ok := strings.Cut(s, ":")
		if !ok {
			continue
		}
		if kind == "settings-file-created" {
			settingsCreated = true
			continue
		}
		arts = append(arts, bindings.RepoArtifact{Kind: kind, Path: path})
	}
	return arts, settingsCreated
}
