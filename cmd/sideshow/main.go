package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/distribute"
	sideshowinit "github.com/ArcavenAE/sideshow/internal/init"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/permissions"
	"github.com/ArcavenAE/sideshow/internal/project"
	"github.com/ArcavenAE/sideshow/internal/release"
	"github.com/ArcavenAE/sideshow/internal/repopath"
	"github.com/ArcavenAE/sideshow/internal/weave"
)

// Set by ldflags at build time. Defaults are for local builds.
// CI injects: -X main.version=... -X main.channel=alpha
var (
	version = "dev"
	channel = "" //nolint:unused // set via ldflags, used in future updater
)

func usage() {
	fmt.Fprintf(os.Stderr, `sideshow — content pack manager for AI CLI tools

Usage:
  sideshow install <pack> --from <path>   Install a pack from a local path
  sideshow init [--user <name>] [--project <path>] [--allow-outside <path>]...
                                          Create config shim for BMAD agents
  sideshow init --scope project [--manifest <path>] [--pack <name>] [--dry-run]
                [--allow-outside <path>]...
                                          Distribute pack artifacts to subrepos
  sideshow use <pack> <version>           Activate an installed version + sync bindings
  sideshow setup [--repo <path>] [--from <pack>=<path>]... [--dry-run] [--allow-outside <path>]...
                                          Install and enable what the repo's sideshow.lock declares
  sideshow uninstall <pack>[@<version>] [--yes] [--dry-run]
                                          List, then remove, what install and sync wrote for a pack
  sideshow list                           List installed packs (all versions, active marked)
  sideshow commands sync                  Sync commands + skills bindings (pack content
                                          and registered _<pack>-custom/skills/ sources).
                                          Nothing else may change the skills and
                                          commands folders while it runs. An entry an
                                          interrupted process left partly removed stays;
                                          the next run names it once and no longer records
                                          it. When a removal returns an error, the rest is
                                          recorded and a later sync tries again.
  sideshow project init <pack> [--user-name <name>] [--allow-outside <path>]... [--dry-run]
                                          Apply consumer-repo convention to cwd and
                                          register it as a custom-skills source.
                                          What init and project init write into a
                                          project stays inside it (in init --scope
                                          project, a repo's file stays inside that repo);
                                          --allow-outside names a path outside that may
                                          be written. A refused write exits 1.
  sideshow project unregister <pack> [--repo <path>]
                                          Remove a repo from the custom-skills source
                                          registry (next sync withdraws its skills)
  sideshow status                         Show installation status
  sideshow coexist <pack> [--repo <path>] [--sideshow-active]  Read-only foreign-install census and coexistence findings
  sideshow enable <pack>[@<ver>] [--repo <path>] [--scope local|project] [--override-stale-lock] [--allow-outside <path>]...  Activate a pack in one repo (repo-bindings)
  sideshow disable <pack> [--repo <path>] [--override-stale-lock] [--allow-outside <path>]...  Reverse an enable exactly (ledger replay)
  sideshow activate <pack> [--repo <path>] [--agent <name>] [--allow-outside <path>]...  Consented persona flip (repo default agent)
  sideshow deactivate <pack> [--repo <path>] [--allow-outside <path>]...  Remove the persona flip only (prefix-guarded)
  sideshow coexist-check <pack> [--repo <path>]  Read-only enable/adopt preflight (ten checks)
  sideshow doctor [<pack>] [--layer <n,...>] [--repo <path>] [--json] [--strict]
                                          Read-only health report over store, receipts,
                                          and ledger (layers 1,3,4,5; docs/doctor-spec.md)
  sideshow adopt <pack>[@<ver>] [--repo <path>] [--scope local|project] [--allow-version-change]
                                          [--rewrite-agent] [--dry-run] [--override-stale-lock] [--allow-outside <path>]...  Convert a repo from the foreign (claude-mp) channel
  sideshow adopt <pack> --finish          Report remaining foreign residue (print-only)
  sideshow adopt <pack> --migrate-user-scope [--also-repo <path>] [--sweep-root <dir>] [--commit-consent]
                                          [--override-stale-lock] [--yes] [--allow-outside <path>]...
                                          Move a machine-wide foreign enable to per-repo enables
  sideshow version                        Show version

Install options:
  --from <path>          Source directory (required for now)
  --yes, -y              Skip confirmation prompts
  --no-activate          Install without flipping the active version
                         (first install of a pack always activates)
  --force                Write over a version already in the store (default: refuse)
  --no-permissions       Don't configure Claude Code read permissions
  --scope user|project   Where to add permissions (default: user)
  --allow-outside <path> With --scope project, allow a write outside the project
                         at this path (repeatable)

Init options:
  --user <name>          Name agents should call you (default: from pack config)
  --project <path>       Project directory to init (default: current directory)
  --scope project        Distribute artifacts to subrepos via repos.yaml
  --manifest <path>      Path to repos.yaml (default: repos.yaml in cwd)
  --pack <name>          Pack to distribute (default: all packs with distribute section)
  --dry-run              Show what would change without writing (default for first run)

Examples:
  sideshow install bmad --from ~/work/ftc/_bmad
  sideshow install bmad --from ~/work/ftc/_bmad --yes
  sideshow init
  sideshow init --user "Michael"
  sideshow init --scope project --dry-run
  sideshow init --scope project
  sideshow commands sync
`)
}

// verbHelp is the usage line and flags of the verbs that have help of
// their own; any other verb falls back to the full usage (sideshow#100).
var verbHelp = map[string]string{
	"enable": `Usage: sideshow enable <pack>[@<version>] [--repo <path>] [--scope local|project] [--override-stale-lock] [--allow-outside <path>]...

Activate a pack in one repo (repo-bindings).

Flags:
  --repo <path>          Repo to enable in (default: current directory)
  --scope local|project  local (default) keeps registration in settings.local.json;
                         project copies the pack in and commits registration to settings.json
  --override-stale-lock  Proceed past a stale running-factory lock
  --allow-outside <path> Allow a write outside the repo at this path (repeatable)
`,
	"setup": `Usage: sideshow setup [--repo <path>] [--from <pack>=<path>]... [--dry-run] [--allow-outside <path>]...

Install and enable what the repo's sideshow.lock declares.

Flags:
  --repo <path>          Repo to set up (default: current directory)
  --from <pack>=<path>   Release folder for a pack that is not installed (repeatable)
  --dry-run              Run the checks and say what would change. Writing the
                         store and the repo can still fail on the real run.
  --allow-outside <path> Allow a write outside the repo at this path (repeatable)
`,
	"uninstall": `Usage: sideshow uninstall <pack>[@<version>] [--yes] [--dry-run]

Remove a pack, or one version, from this machine. It lists what it would
remove and removes nothing without --yes. Disable it in every repo first.
Nothing else may change the skills and commands folders while it runs.
A skill or command that an interrupted process left partly removed stays; the
next run names it once and no longer records it. When a removal returns an
error, the rest is recorded and a later sync tries again.

Flags:
  --yes, -y   Remove the listed files
  --dry-run   List and exit
`,
	"disable": `Usage: sideshow disable <pack> [--repo <path>] [--override-stale-lock] [--allow-outside <path>]...

Reverse an enable exactly (ledger replay).

Flags:
  --repo <path>          Repo to disable in (default: current directory)
  --override-stale-lock  Proceed past a stale running-factory lock
  --allow-outside <path> Allow a write outside the repo at this path (repeatable)
                         Needed again here if enable needed it
`,
}

// helpFor returns the per-verb help that args (os.Args[1:]) ask for, or
// false when the request is for the full usage or is not a help request.
func helpFor(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	verb := ""
	switch {
	case args[0] == "help" && len(args) > 1:
		verb = args[1]
	case args[0] != "help":
		for _, a := range args[1:] {
			if a == "-h" || a == "--help" {
				verb = args[0]
				break
			}
		}
	}
	text, ok := verbHelp[verb]
	return text, ok
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	// Help anywhere on the command line prints usage and performs no
	// action. This runs before dispatch so no subcommand can execute
	// as a side effect of asking for help (sideshow#57).
	if text, ok := helpFor(os.Args[1:]); ok {
		fmt.Fprint(os.Stderr, text)
		return
	}
	for _, a := range os.Args[1:] {
		if a == "-h" || a == "--help" {
			usage()
			return
		}
	}

	var err error

	switch os.Args[1] {
	case "init":
		err = runInit(os.Args[2:])
	case "install":
		err = runInstall(os.Args[2:])
	case "use":
		err = runUse(os.Args[2:])
	case "list":
		err = runList()
	case "commands":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: sideshow commands sync")
			os.Exit(1)
		}
		switch os.Args[2] {
		case "sync":
			err = runCommandsSync()
		default:
			fmt.Fprintf(os.Stderr, "unknown commands subcommand: %s\n", os.Args[2])
			os.Exit(1)
		}
	case "project":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: sideshow project <subcommand>")
			os.Exit(1)
		}
		switch os.Args[2] {
		case "init":
			err = runProjectInitForPack(os.Args[3:])
		case "unregister":
			err = runProjectUnregister(os.Args[3:])
		default:
			fmt.Fprintf(os.Stderr, "unknown project subcommand: %s\n", os.Args[2])
			os.Exit(1)
		}
	case "status":
		err = runStatus()
	case "activate":
		err = runActivate(os.Args[2:])
	case "deactivate":
		err = runDeactivate(os.Args[2:])
	case "setup":
		err = runSetup(os.Args[2:])
	case "uninstall":
		err = runUninstall(os.Args[2:])
	case "enable":
		err = runEnable(os.Args[2:])
	case "disable":
		err = runDisable(os.Args[2:])
	case "coexist-check":
		err = runCoexistCheck(os.Args[2:])
	case "doctor":
		err = runDoctor(os.Args[2:])
	case "adopt":
		err = runAdopt(os.Args[2:])
	case "coexist":
		err = runCoexist(os.Args[2:])
	case "version", "--version", "-V", "-v":
		fmt.Printf("sideshow %s\n", version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		usage()
		os.Exit(1)
	}

	if err != nil {
		var ec exitCodeError
		if errors.As(err, &ec) {
			// The command already printed its report; the code is
			// the whole message.
			os.Exit(ec.code)
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runInit(args []string) error {
	var userName string
	var projectRoot string
	var scope string
	var manifestPath string
	var packName string
	var dryRun bool
	var allowOutside []string

	for i := 0; i < len(args); i++ {
		if v, next, ok, err := allowOutsideArg(args, i); ok {
			if err != nil {
				return err
			}
			allowOutside, i = append(allowOutside, v), next
			continue
		}
		switch args[i] {
		case "--user":
			if i+1 < len(args) {
				userName = args[i+1]
				i++
			}
		case "--project":
			if i+1 < len(args) {
				projectRoot = args[i+1]
				i++
			}
		case "--scope":
			if i+1 < len(args) {
				scope = args[i+1]
				i++
			}
		case "--manifest":
			if i+1 < len(args) {
				manifestPath = args[i+1]
				i++
			}
		case "--pack":
			if i+1 < len(args) {
				packName = args[i+1]
				i++
			}
		case "--dry-run":
			dryRun = true
		default:
			return fmt.Errorf("unknown flag for init: %s (see 'sideshow --help')", args[i])
		}
	}

	if scope == "project" {
		return runInitProject(projectRoot, manifestPath, packName, dryRun, allowOutside...)
	}

	// Default: repo-scope init (existing behavior)
	return sideshowinit.Run(projectRoot, userName, allowOutside...)
}

func runInitProject(projectRoot, manifestPath, packFilter string, dryRun bool, allowOutside ...string) error {
	// Resolve project root
	if projectRoot == "" {
		var err error
		projectRoot, err = os.Getwd()
		if err != nil {
			return fmt.Errorf("get working directory: %w", err)
		}
	}
	projectRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return fmt.Errorf("resolve project root: %w", err)
	}

	// Find repos.yaml
	if manifestPath == "" {
		manifestPath = project.FindReposManifest(projectRoot)
		if manifestPath == "" {
			return fmt.Errorf("repos.yaml not found in %s (use --manifest to specify)", projectRoot)
		}
	}

	// Parse repos.yaml
	manifest, err := project.LoadReposManifest(manifestPath)
	if err != nil {
		return err
	}

	// Resolve subrepos
	repos := project.ResolveSubrepos(projectRoot, manifest)
	// A repo folder must land inside the project, or be named on the command
	// line. One that does neither is left alone and the others go on.
	var present, absent int
	refusedRepos := map[string]error{}
	for _, r := range repos {
		if !r.Present {
			absent++
			continue
		}
		present++
		if _, err := repopath.Resolve(projectRoot, r.AbsPath, allowOutside); err != nil {
			refusedRepos[r.Name] = repoFolderError(r.RelPath, err)
		}
	}
	fmt.Printf("Project: %s\n", filepath.Base(projectRoot))
	fmt.Printf("Repos: %d present, %d not cloned\n\n", present, absent)

	// Initialize project identity. Without one there is no project to record
	// against, so a refusal here stops the run before any write.
	existingID, err := project.LoadIdentity(projectRoot)
	if err != nil {
		return err
	}
	if existingID == nil {
		if _, err := repopath.Resolve(projectRoot, project.IdentityPath(projectRoot), allowOutside); err != nil {
			if dryRun {
				fmt.Printf("would refuse: %v\n", err)
			}
			return fmt.Errorf("write refused: %w", err)
		}
	}
	// A dry run does not create the identity. A project with none has no
	// receipts either, so an empty ID finds what the real run would find.
	id := existingID
	switch {
	case id != nil:
		fmt.Printf("Project ID: %s\n\n", id.ID)
	case dryRun:
		id = &project.Identity{}
		fmt.Printf("would create .sideshow/project.yaml\n\n")
	default:
		id, err = project.InitIdentity(projectRoot, filepath.Base(projectRoot), filepath.Base(manifestPath))
		if err != nil {
			return fmt.Errorf("init project identity: %w", err)
		}
		fmt.Printf("Project ID: %s\n\n", id.ID)
	}

	// Load registry
	reg, err := pack.LoadRegistry()
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}

	// Find packs with distribute manifests
	type packInfo struct {
		name     string
		version  string
		root     string
		manifest distribute.Manifest
	}
	var packs []packInfo

	for _, p := range reg.Packs {
		if packFilter != "" && p.Name != packFilter {
			continue
		}

		// Resolve the pack root through the "current" symlink
		packRoot, err := filepath.EvalSymlinks(p.Path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  warning: cannot resolve pack %s: %v\n", p.Name, err)
			continue
		}

		packYAML, err := distribute.LoadPackYAML(packRoot)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  warning: cannot read pack.yaml for %s: %v\n", p.Name, err)
			continue
		}
		if packYAML == nil {
			continue // no pack.yaml — skip silently
		}
		if packYAML.Distribute.IsEmpty() {
			continue // no distribute section
		}

		packs = append(packs, packInfo{
			name:     p.Name,
			version:  p.Version,
			root:     packRoot,
			manifest: packYAML.Distribute,
		})
	}

	if len(packs) == 0 {
		fmt.Println("No packs with distribute sections found.")
		fmt.Println("Add a 'distribute' section to your pack's pack.yaml to enable project distribution.")
		return nil
	}

	// Distribute to each repo
	var allResults []distribute.Result
	var recorded []func(*pack.Registry)

	for _, p := range packs {
		fmt.Printf("Pack: %s %s\n", p.name, p.version)

		opts := distribute.Options{
			DryRun:      dryRun,
			PackName:    p.name,
			PackVersion: p.version,
			PackRoot:    p.root,

			AllowOutside: allowOutside,
		}

		for _, repo := range repos {
			if rerr, ok := refusedRepos[repo.Name]; ok {
				// A result with an error is not recorded, so the repo keeps
				// the receipts it had.
				allResults = append(allResults, distribute.Result{RepoName: repo.Name, Error: rerr})
				verb := "error"
				if dryRun {
					verb = "would refuse"
				}
				fmt.Printf("  %s/\n    %s: %v\n", repo.Name, verb, rerr)
				continue
			}

			// File artifacts have no in-file ownership marker, so the prior
			// receipt is how distributeFile tells its own unmodified output
			// from a file the user has since edited. Per repo, per pack.
			repoOpts := opts
			repoOpts.PriorChecksums = distribute.PriorChecksums(
				reg, id.ID, projectRoot, filepath.Base(manifestPath), repo.Name, p.name)
			// Rules carry a marker, but the marker only says who created the
			// file. The receipt says what its bytes were.
			repoOpts.PriorRuleChecksums = distribute.PriorRuleChecksums(
				reg, id.ID, projectRoot, filepath.Base(manifestPath), repo.Name, p.name)

			result := distribute.ToRepo(repo, &p.manifest, repoOpts)
			allResults = append(allResults, result)

			if result.Skipped {
				fmt.Printf("  %s/ — not cloned (skipped)\n", repo.Name)
				continue
			}

			fmt.Printf("  %s/\n", repo.Name)
			for _, action := range result.Actions {
				icon := statusIcon(action.Status)
				fmt.Printf("    %s %s — %s\n", icon, action.Path, action.Detail)
			}
		}

		// Record results to registry (even in dry-run, for tracking)
		if !dryRun {
			distribute.RecordResults(reg, id.ID, projectRoot, filepath.Base(manifestPath), allResults, opts)
			results, recordOpts := allResults, opts
			recorded = append(recorded, func(r *pack.Registry) {
				distribute.RecordResults(r, id.ID, projectRoot, filepath.Base(manifestPath), results, recordOpts)
			})
		}

		fmt.Println()
	}

	// Save registry
	if !dryRun {
		// Replay this run's results and update project last_seen on a
		// registry read under the store lock, so a concurrent install or
		// run does not lose either update. The lock covers this registry
		// write, not the file distribution above: two runs on one project
		// can still both write the same files, and the second ends in a
		// reported skip.
		if err := pack.UpdateRegistry(func(r *pack.Registry) error {
			for _, record := range recorded {
				record(r)
			}
			proj := r.FindOrCreateProject(id.ID)
			inst := proj.FindOrCreateInstallation(projectRoot, filepath.Base(manifestPath))
			inst.LastSeen = time.Now().UTC().Format(time.RFC3339)
			return nil
		}); err != nil {
			return fmt.Errorf("save registry: %w", err)
		}
	}

	// Print summary
	var wrote, merged, skipped, conflicts, failed, skippedRepos, refused int
	for _, r := range allResults {
		if r.Skipped {
			skippedRepos++
			continue
		}
		if r.Error != nil {
			continue
		}
		for _, a := range r.Actions {
			if a.Refused {
				refused++
			}
			switch a.Status {
			case "wrote":
				wrote++
			case "merged":
				merged++
			case "skipped":
				skipped++
			case "conflict":
				conflicts++
			case "error":
				failed++
			}
		}
	}

	if dryRun {
		fmt.Println("=== DRY RUN (no files changed) ===")
	}
	fmt.Printf("Summary: %d repos processed, %d not cloned\n", present-len(refusedRepos), absent)
	if len(refusedRepos) > 0 {
		fmt.Printf("  %d repo folder(s) refused\n", len(refusedRepos))
	}
	fmt.Printf("  %d wrote, %d merged, %d skipped, %d conflicts, %d errors\n",
		wrote, merged, skipped, conflicts, failed)

	// Session restart warning
	if wrote > 0 || merged > 0 || dryRun {
		fmt.Println()
		fmt.Println("┌──────────────────��──────────────────────────────┐")
		fmt.Println("│  RESTART REQUIRED                               │")
		fmt.Println("│                                                 │")
		fmt.Println("│  Running Claude Code and forestage sessions     │")
		fmt.Println("│  will NOT see these changes until restarted.    │")
		fmt.Println("│                                                 │")
		fmt.Println("│  .claude/settings.json → hooks load at start    │")
		fmt.Println("│  .claude/rules/*.md    → read at session start  │")
		fmt.Println("│  CLAUDE.md             → read at session start  │")
		fmt.Println("│                                                 │")
		fmt.Println("│  Restart any active sessions in affected repos. │")
		fmt.Println("└─────────────────────────────────────────────────┘")
	}

	return refusedError(refused + len(refusedRepos))
}

// allowOutsideArg reads --allow-outside at args[i], in either form. ok is
// false when args[i] is some other argument; next is the last index used. A
// value starting with "-" is refused, so a forgotten path cannot swallow the
// flag that follows it.
func allowOutsideArg(args []string, i int) (value string, next int, ok bool, err error) {
	const flag = "--allow-outside"
	next = i
	switch {
	case args[i] == flag:
		if i+1 < len(args) {
			next = i + 1
			value = args[next]
		}
	case strings.HasPrefix(args[i], flag+"="):
		value = strings.TrimPrefix(args[i], flag+"=")
	default:
		return "", i, false, nil
	}
	if value == "" || strings.HasPrefix(value, "-") {
		err = errors.New(flag + ` needs a path; write a path that really starts with "-" as ./-name`)
	}
	return value, next, true, err
}

// repoFolderError words a refusal for a whole repo folder.
func repoFolderError(relPath string, err error) error {
	var outside *repopath.OutsideError
	if errors.As(err, &outside) {
		return fmt.Errorf("repo folder %s resolves to %s, outside the project; nothing written in it. To allow: --allow-outside %s",
			relPath, outside.Resolved, repopath.Quote(outside.Resolved))
	}
	return err
}

// refusedError makes a run that refused a write exit nonzero.
func refusedError(n int) error {
	if n == 0 {
		return nil
	}
	return fmt.Errorf("%d write(s) refused because they would land outside the repo or through a link that points at nothing", n)
}

func statusIcon(status string) string {
	switch status {
	case "wrote":
		return "+"
	case "merged":
		return "~"
	case "skipped":
		return "-"
	case "conflict":
		return "!"
	case "error":
		return "X"
	default:
		return "?"
	}
}

// sha256DigestRE is the shape --sha256 takes: a hex sha256 digest.
var sha256DigestRE = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func runInstall(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: sideshow install <pack> --from <path> [--sha256 <digest>] [--yes] [--force] [--no-activate] [--no-permissions] [--allow-outside <path>]... [--scope user|project]")
	}

	name := args[0]
	var fromPath string
	var sha256Pin string
	autoYes := false
	noPerms := false
	noActivate := false
	force := false
	scope := permissions.ScopeUser
	scopeExplicit := false
	var allowOutside []string

	for i := 1; i < len(args); i++ {
		if v, next, ok, err := allowOutsideArg(args, i); ok {
			if err != nil {
				return err
			}
			allowOutside, i = append(allowOutside, v), next
			continue
		}
		switch args[i] {
		case "--from":
			if i+1 < len(args) {
				fromPath = args[i+1]
				i++
			}
		case "--sha256":
			if i+1 >= len(args) {
				return fmt.Errorf("--sha256 needs a value: the tarball digest to pin")
			}
			if !sha256DigestRE.MatchString(args[i+1]) {
				return fmt.Errorf("--sha256 needs a 64-character hex digest, got %q", args[i+1])
			}
			sha256Pin = args[i+1]
			i++
		case "--yes", "-y":
			autoYes = true
		case "--no-activate":
			noActivate = true
		case "--force":
			force = true
		case "--no-permissions":
			noPerms = true
		case "--scope":
			if i+1 < len(args) {
				switch args[i+1] {
				case "user":
					scope = permissions.ScopeUser
				case "project":
					scope = permissions.ScopeProject
				default:
					return fmt.Errorf("unknown scope: %s (use 'user' or 'project')", args[i+1])
				}
				scopeExplicit = true
				i++
			}
		default:
			return fmt.Errorf("unknown flag for install: %s (see 'sideshow --help')", args[i])
		}
	}

	if fromPath == "" {
		return fmt.Errorf("--from <path> is required (git install not yet implemented)")
	}

	installOpts := pack.InstallOptions{Activate: !noActivate, Force: force}
	installFrom := fromPath
	if _, _, ok := release.Locate(fromPath); ok {
		verifier, err := installVerifier()
		if err != nil {
			return err
		}
		res, err := release.Verify(fromPath, name, verifier, release.Options{SHA256: sha256Pin})
		if err != nil {
			return fmt.Errorf("refusing %s: %w", fromPath, err)
		}
		defer res.Cleanup()
		for _, w := range res.Warnings {
			fmt.Fprintf(os.Stderr, "warning: %s\n", w)
		}
		fmt.Printf("Verified %s (sha256 %s).\n", fromPath, res.TarballSHA256)
		installFrom = res.Root
		installOpts.TarballSHA256 = res.TarballSHA256
		installOpts.Verified = true
	} else if sha256Pin != "" {
		return fmt.Errorf("--sha256 pins a signed release tarball; %s is not one", fromPath)
	}

	if err := pack.Install(name, installFrom, installOpts); err != nil {
		return err
	}

	// Configure Claude Code permissions.
	if noPerms {
		return nil
	}

	// SIDESHOW_HOME signals a non-default data dir — typically a probe,
	// test, or scoped install. Don't write to user-global permissions
	// unless the caller explicitly asked for it via --scope.
	if os.Getenv("SIDESHOW_HOME") != "" && !scopeExplicit {
		fmt.Printf("\nSIDESHOW_HOME is set; skipping Claude Code permission configuration.\n")
		fmt.Printf("Pass --scope user or --scope project to configure permissions explicitly.\n")
		return nil
	}

	packPath := pack.PacksDir()
	settingsFile := permissions.SettingsPath(scope, ".")

	if !autoYes && !consentToPermissions(os.Stdin, os.Stdout, stdinIsTerminal(), packPath, settingsFile) {
		return nil
	}

	if err := permissions.ConfigureForScope(scope, packPath, ".", allowOutside...); err != nil {
		var outside *repopath.OutsideError
		var missing *repopath.MissingTargetError
		if errors.As(err, &outside) || errors.As(err, &missing) {
			return fmt.Errorf("%s is installed, but its permission was not written: %w", name, err)
		}
		fmt.Fprintf(os.Stderr, "warning: failed to configure permissions: %v\n", err)
		fmt.Println("You may need to add the permission manually or accept prompts in Claude Code.")
	}

	return nil
}

// stdinIsTerminal reports whether stdin is an interactive terminal.
// Fails closed: a Stat error means "not a terminal", because the
// consequence of guessing wrong is writing a permission nobody
// approved.
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// consentToPermissions asks whether to write Claude Code permission
// entries and reports the answer.
//
// It never infers consent from an absent answer (sideshow#94). The
// prompt documents a [Y/n] default, and the original read treated
// anything that was not "n"/"no" as yes — including the empty string
// an EOF returns. A piped or redirected install therefore granted
// Read permissions with nobody answering. Two cases now mean no: a
// non-interactive stdin, which cannot answer at all, and an EOF with
// nothing typed. Same family as the SIDESHOW_HOME contamination fix
// just above: the install path must not assume an environment it did
// not check.
//
// A bare Enter on a terminal is still yes. The bug is answers that
// were never given, not answers given tersely. --yes remains the
// intentional automation path and is handled by the caller.
// The writer is injected rather than written through fmt.Printf so the
// tests can run in parallel without swapping os.Stdout. Write errors on
// the prompt stream are discarded explicitly: a consent decision must
// not turn on whether the terminal accepted the question.
func consentToPermissions(in io.Reader, out io.Writer, isTerminal bool, packPath, settingsFile string) bool {
	if !isTerminal {
		_, _ = fmt.Fprintf(out, "\nstdin is not a terminal, so the permission prompt cannot be answered.\n")
		_, _ = fmt.Fprintf(out, "Skipping Claude Code permission configuration; re-run with --yes to configure it without prompting.\n")
		return false
	}

	_, _ = fmt.Fprintf(out, "\nConfigure Claude Code to read from %s?\n", packPath)
	_, _ = fmt.Fprintf(out, "  This adds Read(%s/) to %s\n", packPath, settingsFile)
	_, _ = fmt.Fprintf(out, "  [Y/n]: ")

	answer, readErr := bufio.NewReader(in).ReadString('\n')
	answer = strings.TrimSpace(strings.ToLower(answer))
	if readErr != nil && answer == "" {
		_, _ = fmt.Fprintf(out, "\nNo answer read (input closed). Skipping; re-run with --yes to configure permissions.\n")
		return false
	}
	if answer == "n" || answer == "no" {
		_, _ = fmt.Fprintf(out, "Skipped. You may be prompted by Claude Code when accessing pack files.\n")
		return false
	}
	return true
}

// afterActivate is where a test looks between the two halves of use.
var afterActivate = func() {}

// runUse activates an installed pack version and re-syncs bindings so
// the flip is honest end-to-end (stale artifacts from the previously
// active version are reconciled away by the sync manifest).
func runUse(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: sideshow use <pack> <version>")
	}
	name, version := args[0], args[1]

	// One lock over both halves, so nothing changes the store between them.
	unlock, err := pack.LockStore()
	if err != nil {
		return err
	}
	defer unlock()
	if err := pack.ActivateLocked(name, version); err != nil {
		return err
	}
	fmt.Printf("Activated %s %s\n", name, version)
	afterActivate()

	// A plugin-class pack syncs no user-scope bindings, so the sync
	// summary below reads as a no-op. What use did change is the version
	// a later enable binds by default (aae-orc-y75sj). An unreadable
	// pack.yaml says nothing here; the sync below reports it.
	if act, actErr := pack.LoadActivation(filepath.Join(pack.PacksDir(), name, version)); actErr == nil && (act.PluginClass() || (act != nil && act.PerRepoRequired)) {
		fmt.Printf("  No user-scope bindings are created for %s. 'sideshow enable %s' with no @version now binds %s; repos already enabled keep the version they were enabled with.\n", name, name, version)
	}

	return bindings.SyncLocked()
}

func runList() error {
	packs, err := pack.List()
	if err != nil {
		return err
	}

	if len(packs) == 0 {
		fmt.Println("No packs installed.")
		return nil
	}

	fmt.Printf("%-20s %-15s %-7s %s\n", "PACK", "VERSION", "ACTIVE", "PATH")
	for _, p := range packs {
		versions, active, vErr := pack.InstalledVersions(p.Name)
		if vErr != nil || len(versions) == 0 {
			// Fall back to the registry's single-version view.
			fmt.Printf("%-20s %-15s %-7s %s\n", p.Name, p.Version, "*", p.Path)
			continue
		}
		for _, v := range versions {
			mark := ""
			if v == active {
				mark = "*"
			}
			fmt.Printf("%-20s %-15s %-7s %s\n", p.Name, v, mark,
				filepath.Join(pack.PacksDir(), p.Name, v))
		}
	}

	// Pin disclosure per installed version (aae-orc-soh8q). An unreadable
	// pack.yaml is reported on its line; it does not fail the listing.
	fmt.Println()
	fmt.Println("PINS")
	for _, p := range packs {
		versions, _, vErr := pack.InstalledVersions(p.Name)
		if vErr != nil || len(versions) == 0 {
			versions = []string{p.Version}
		}
		for _, v := range versions {
			line := ""
			c, cErr := pack.LoadComposition(filepath.Join(pack.PacksDir(), p.Name, v))
			if cErr != nil {
				line = "pin data unreadable: " + cErr.Error()
			} else {
				line = c.Summary()
			}
			fmt.Printf("%s %s: %s\n", p.Name, v, line)
		}
	}
	return nil
}

func runCommandsSync() error {
	if err := bindings.Sync(); err != nil {
		return err
	}
	warnIfCurrentRepoUnbound()
	return nil
}

// runProjectInitForPack applies a pack's distribute manifest to the
// current working directory — chiefly gitignore entries so consumer
// repos don't commit sideshow-managed scaffolding.
// Implements aae-orc-f6ei.
// runProjectUnregister removes a repo + pack pair from the
// custom-skills source registry:
//
//	sideshow project unregister <pack> [--repo <path>]
//
// The escape hatch registration never had: project init and sync
// auto-register, and until this verb the only exits were deleting the
// directory or hand-editing custom-sources.yaml.
func runProjectUnregister(args []string) error {
	if len(args) < 1 || len(args[0]) == 0 || args[0][0] == '-' {
		return fmt.Errorf("usage: sideshow project unregister <pack> [--repo <path>]")
	}
	packName := args[0]
	repoDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--repo":
			if i+1 >= len(args) {
				return fmt.Errorf("--repo requires a path")
			}
			i++
			repoDir = args[i]
		default:
			return fmt.Errorf("unknown flag for project unregister: %s (see 'sideshow --help')", args[i])
		}
	}

	removed, err := bindings.UnregisterCustomSource(repoDir, packName)
	if err != nil {
		return err
	}
	if !removed {
		fmt.Printf("%s is not a registered %s custom-skills source; nothing to do\n", repoDir, packName)
		return nil
	}
	fmt.Printf("Unregistered %s as a %s custom-skills source.\n", repoDir, packName)
	fmt.Println("Run 'sideshow commands sync' to withdraw its served skills.")
	// Sync auto-registers any cwd that carries custom skill content,
	// so an unregister only sticks for repos you do not sync from
	// within. Say so rather than letting the re-registration surprise.
	if entries, dirErr := os.ReadDir(filepath.Join(repoDir, "_"+packName+"-custom", "skills")); dirErr == nil && len(entries) > 0 {
		fmt.Printf("note: %s still contains _%s-custom/skills/; a sync run from inside it will re-register it\n", repoDir, packName)
	}
	return nil
}

// projectInitUsage is the per-command usage string, read by usage_drift_test.go.
const projectInitUsage = "usage: sideshow project init <pack> [--user-name <name>] [--allow-outside <path>]... [--dry-run]"

func runProjectInitForPack(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("%s", projectInitUsage)
	}
	packName := args[0]
	dryRun := false
	userName := ""
	var allowOutside []string
	for i := 1; i < len(args); i++ {
		a := args[i]
		if v, next, ok, err := allowOutsideArg(args, i); ok {
			if err != nil {
				return err
			}
			allowOutside, i = append(allowOutside, v), next
			continue
		}
		switch {
		case a == "--dry-run" || a == "-n":
			dryRun = true
		case a == "--user-name":
			if i+1 >= len(args) {
				return fmt.Errorf("--user-name requires a value")
			}
			i++
			userName = args[i]
		case strings.HasPrefix(a, "--user-name="):
			userName = strings.TrimPrefix(a, "--user-name=")
		}
	}

	// Resolve pack user-install path via the current symlink.
	packLink := filepath.Join(pack.PacksDir(), packName, "current")
	packRoot, err := filepath.EvalSymlinks(packLink)
	if err != nil {
		return fmt.Errorf("pack %s not installed at %s: run 'sideshow install %s --from <path>' first", packName, packLink, packName)
	}

	// Load pack.yaml — this is what carries consumer-repo convention.
	packYAML, err := distribute.LoadPackYAML(packRoot)
	if err != nil {
		return fmt.Errorf("load pack.yaml: %w", err)
	}
	if packYAML == nil {
		return fmt.Errorf("pack %s has no pack.yaml at %s — the pack does not declare a consumer-repo convention and cannot be project-init'd", packName, packRoot)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get cwd: %w", err)
	}

	fmt.Printf("Applying %s %s consumer-repo convention to %s\n", packYAML.Name, packYAML.Version, cwd)
	if dryRun {
		fmt.Println("(dry run — no changes written)")
	}

	// Create per-repo directories (checked in by convention).
	refused := 0
	report := func(err error) {
		refused++
		if dryRun {
			fmt.Printf("  would refuse: %v\n", err)
			return
		}
		fmt.Fprintf(os.Stderr, "  error: %v\n", err)
	}
	customDir := filepath.Join(cwd, fmt.Sprintf("_%s-custom", packName))
	outputDir := filepath.Join(cwd, fmt.Sprintf("_%s-output", packName))
	for _, d := range []string{customDir, outputDir} {
		if _, statErr := os.Stat(d); os.IsNotExist(statErr) {
			if _, err := repopath.Resolve(cwd, d, allowOutside); err != nil {
				report(err)
			} else if dryRun {
				fmt.Printf("  would create %s/\n", filepath.Base(d))
			} else {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return fmt.Errorf("create %s: %w", d, err)
				}
				fmt.Printf("  created %s/\n", filepath.Base(d))
			}
		} else {
			fmt.Printf("  %s/ already present\n", filepath.Base(d))
		}
	}

	// Apply the distribute manifest (gitignore entries, etc.) to cwd.
	repo := project.Subrepo{
		Name:    filepath.Base(cwd),
		AbsPath: cwd,
		Present: true,
	}

	// The receipt this path reads and writes lives in the same registry as the
	// orchestrator path's, under a key derived from cwd alone: the repo's own
	// identity if it has one, else a hash of the resolved path, and one fixed
	// manifest name. A moved repo has no receipt, which is the fail-safe
	// direction: a file is then user-authored, and a rule is adopted only when
	// its bytes already equal the current content. Two keys for one repo (this
	// path and the orchestrator's) are fine: the same pack bytes give the same
	// sha, and a receipt that lags current bytes is moved, not read as an edit.
	reg, err := pack.LoadRegistry()
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}
	projectID, root, err := project.SingleRepoKey(cwd)
	if err != nil {
		return fmt.Errorf("project init: resolve repo key: %w", err)
	}
	// The repo name is part of the key, so take it from the resolved root: the
	// same repo reached through a symlink must find its receipt.
	repo.Name = filepath.Base(root)
	distOpts := distribute.Options{
		DryRun:      dryRun,
		PackName:    packYAML.Name,
		PackVersion: packYAML.Version,
		PackRoot:    packRoot,

		AllowOutside: allowOutside,
		PriorChecksums: distribute.PriorChecksums(
			reg, projectID, root, project.SingleRepoManifest, repo.Name, packYAML.Name),
		PriorRuleChecksums: distribute.PriorRuleChecksums(
			reg, projectID, root, project.SingleRepoManifest, repo.Name, packYAML.Name),
	}
	result := distribute.ToRepo(repo, &packYAML.Distribute, distOpts)

	if result.Error != nil {
		return fmt.Errorf("distribute: %w", result.Error)
	}

	// Seed the identity the pack no longer ships (aae-orc-jy1j). After
	// the distribute step, which is what gitignores the user layer.
	if seedsIdentity(packName) {
		err := seedIdentity(cwd, customDir, userName, dryRun, allowOutside...)
		var outside *repopath.OutsideError
		var missing *repopath.MissingTargetError
		switch {
		case errors.As(err, &outside), errors.As(err, &missing):
			report(err)
		case err != nil:
			return err
		}
	}

	// Register this repo as a custom source so `commands sync` binds
	// _<pack>-custom/skills/ from anywhere, not just from this cwd.
	if !dryRun {
		added, regErr := bindings.RegisterCustomSource(cwd, packName)
		if regErr != nil {
			fmt.Fprintf(os.Stderr, "  warning: register custom source: %v\n", regErr)
		} else if added {
			fmt.Printf("  registered custom source (binds %s/skills/ on sync)\n", filepath.Base(customDir))
		}
	}

	wrote := 0
	skipped := 0
	conflicts := 0
	for _, a := range result.Actions {
		switch a.Status {
		case "wrote", "merged":
			wrote++
			fmt.Printf("  %s: %s %s\n", a.Type, a.Status, a.Path)
		case "conflict":
			// Existing content is never replaced; name what was left
			// alone and why (aae-orc-ylmnc).
			conflicts++
			fmt.Printf("  %s: conflict %s: %s\n", a.Type, a.Path, a.Detail)
		case "skipped":
			skipped++
			fmt.Printf("  %s: skipped %s: %s\n", a.Type, a.Path, a.Detail)
		case "error":
			if a.Refused {
				refused++
				if dryRun {
					fmt.Printf("  %s: %s: %s\n", a.Type, a.Path, a.Detail)
					continue
				}
			}
			fmt.Fprintf(os.Stderr, "  %s: error %s: %s\n", a.Type, a.Path, a.Detail)
		}
	}

	if !dryRun {
		// The lock covers this registry write, not the file distribution
		// above. Two runs on one project can still both write the same
		// files, and the second ends in a reported skip.
		if err := pack.UpdateRegistry(func(r *pack.Registry) error {
			distribute.RecordResults(r, projectID, root, project.SingleRepoManifest, []distribute.Result{result}, distOpts)
			return nil
		}); err != nil {
			return fmt.Errorf("save registry: %w", err)
		}
	}

	if conflicts > 0 {
		noun := "conflicts"
		if conflicts == 1 {
			noun = "conflict"
		}
		fmt.Printf("Done: %d wrote, %d already present, %d %s (left untouched; the repo is partly linked into the store)\n", wrote, skipped, conflicts, noun)
	} else {
		fmt.Printf("Done: %d wrote, %d already present\n", wrote, skipped)
	}

	if !dryRun {
		warnIfConfigUnresolved(cwd, packName, packYAML)
	}

	// Weaving runs last, because it operates on the tree the steps above
	// produce. See docs/pack-weaving-spec.md.
	if err := runWeave(cwd, packName, dryRun); err != nil {
		return err
	}
	return refusedError(refused)
}

// runWeave applies the repo's weave declaration, if it has one.
//
// Failures are reported and do not fail the install by default. That default is
// deliberate: see docs/pack-weaving-spec.md § verification for the three lines
// of evidence behind it.
func runWeave(cwd, packName string, dryRun bool) error {
	res, found, err := weave.ApplyForPack(cwd, packName, weave.Options{DryRun: dryRun})
	if err != nil {
		// A malformed or unsupported declaration is an install error: the repo
		// asked for weaving and did not get it.
		return fmt.Errorf("weave: %w", err)
	}
	if !found {
		return nil
	}

	applied, skipped, failed := res.Counts()
	fmt.Printf("Weave: %d applied, %d skipped, %d failed\n", applied, skipped, failed)
	for _, a := range res.Actions {
		switch a.Outcome {
		case weave.Applied:
			fmt.Printf("  %s %s: %s\n", a.Type, a.Name, a.Detail)
		case weave.Failed:
			fmt.Fprintf(os.Stderr, "  %s %s: %s\n", a.Type, a.Name, a.Detail)
		}
	}
	return nil
}

func runStatus() error {
	packs, err := pack.List()
	if err != nil {
		return err
	}

	if len(packs) == 0 {
		fmt.Println("No packs installed.")
		return nil
	}

	if m, mErr := bindings.LoadManifest(); mErr == nil {
		if note := m.IncompleteNote(); note != "" {
			fmt.Println(note)
		}
	}

	for _, p := range packs {
		fmt.Printf("%s %s\n", p.Name, p.Version)
		act, actErr := pack.LoadActivation(p.Path)
		if actErr != nil {
			// Fail closed, matching the sync loop: no binding counts
			// for a pack whose activation contract cannot be read.
			fmt.Printf("  activation: ERROR: %v; excluded from user-scope sync\n", actErr)
			continue
		}
		if act.PluginClass() {
			scope := act.DefaultScope
			if scope == "" {
				scope = "per-repo"
			}
			fmt.Printf("  activation: %s (%s); bindings do not apply\n", act.Mechanism, scope)
			continue
		}
		if act != nil && act.PerRepoRequired {
			fmt.Printf("  activation: per-repo required; user-scope bindings do not apply\n")
			continue
		}
		available, availErr := bindings.CountForPack(p.Name, p.Path)
		if availErr != nil {
			fmt.Printf("  available: error: %v\n", availErr)
		} else {
			fmt.Printf("  available: %d\n", available)
		}
		synced, syncErr := bindings.SyncedCount(p.Name, p.Path)
		if syncErr != nil {
			fmt.Printf("  synced:    error: %v\n", syncErr)
		} else {
			fmt.Printf("  synced:    %d\n", synced)
		}
		// A diagnostic, not a gate: status still exits 0 (aae-orc-zfkxy).
		if availErr == nil && syncErr == nil && synced < available {
			fmt.Printf("  UNWIRED:   %d of %d artifacts are not synced; run 'sideshow commands sync'\n", available-synced, available)
		}
	}

	sources, err := bindings.ListCustomSources()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: read custom sources: %v\n", err)
		return nil
	}
	if len(sources) > 0 {
		fmt.Println("\nCustom sources:")
		for _, s := range sources {
			fmt.Printf("  %s (pack %s)\n", s.Project, s.Pack)
		}
	}
	return nil
}
