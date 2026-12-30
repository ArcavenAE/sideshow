package distribute

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/project"
	"github.com/ArcavenAE/sideshow/internal/repopath"
)

// markerPrefix is used to identify sideshow-managed files and sections.
const markerPrefix = "<!-- managed by sideshow"

// MarkerPrefix exposes the managed-file marker prefix for read-only
// verification (doctor checks receipted rules files kept it).
const MarkerPrefix = markerPrefix

// SectionBegin and SectionEnd expose the CLAUDE.md section markers
// for read-only verification (doctor checks receipted sections stay
// paired).
func SectionBegin(id string) string { return sectionBegin(id) }

// SectionEnd is SectionBegin's closing pair.
func SectionEnd(id string) string { return sectionEnd(id) }

// sectionBegin returns the begin marker for a CLAUDE.md section.
func sectionBegin(id string) string {
	return fmt.Sprintf("<!-- sideshow:%s:begin -->", id)
}

// sectionEnd returns the end marker for a CLAUDE.md section.
func sectionEnd(id string) string {
	return fmt.Sprintf("<!-- sideshow:%s:end -->", id)
}

// fileMarker returns the ownership marker for a rules file.
func fileMarker(packName, version string) string {
	return fmt.Sprintf("<!-- managed by sideshow:%s:%s -->", packName, version)
}

// hookManagedBy returns the _managed_by value for a settings.json hook.
func hookManagedBy(packName string) string {
	return fmt.Sprintf("sideshow:%s", packName)
}

// Result tracks the outcome of distributing to one repo.
type Result struct {
	RepoName string
	Actions  []Action
	Skipped  bool  // true if directory doesn't exist
	Error    error // fatal error for this repo
}

// Action is one artifact distribution action.
type Action struct {
	Type     string // "rules", "hook", "claude_md", "symlink", "gitignore"
	Path     string // file path affected
	Status   string // "wrote", "merged", "skipped", "conflict", "error"
	Detail   string // human-readable explanation
	Artifact pack.DistributedArtifact

	// RecordReceipt asks RecordResults to keep Artifact in the registry
	// although nothing was written, so a skipped or unchanged file keeps the
	// receipt that lets the next run tell an edit from sideshow's own bytes.
	RecordReceipt bool

	// Refused marks a write that was not made because it would land outside
	// the repo. The run exits nonzero when any action has it.
	Refused bool
}

// Options controls distribution behavior.
type Options struct {
	DryRun      bool
	PackName    string
	PackVersion string
	PackRoot    string // resolved pack root on disk

	// PriorChecksums maps a repo-relative target path to the sha256 sideshow
	// recorded the last time it wrote that path into THIS repo for THIS pack.
	// Only `files:` artifacts consult it, because they carry no in-file
	// ownership marker. Nil is safe and means "no prior record": every existing
	// target is then treated as user-authored and left alone, which is the
	// fail-safe direction.
	PriorChecksums map[string]string

	// PriorRuleChecksums is PriorChecksums for rules: artifacts. It is a
	// separate map so a rule and a file at the same path never read each
	// other's receipt.
	PriorRuleChecksums map[string]string

	// AllowOutside names paths outside the repo that may be written. It comes
	// from the command line only.
	AllowOutside []string
}

// refuse marks action as a write that keeping inside the repo does not allow.
func refuse(action Action, opts Options, err error) Action {
	action.Status = "error"
	action.Refused = true
	action.Detail = err.Error()
	if opts.DryRun {
		action.Detail = "would refuse: " + action.Detail
	}
	return action
}

// keepInside reports why a write to path may not be made, or nil.
func keepInside(repoRoot, path string, opts Options) error {
	_, err := repopath.Resolve(repoRoot, path, opts.AllowOutside)
	return err
}

// ToRepo distributes artifacts from the manifest to a single subrepo.
func ToRepo(repo project.Subrepo, manifest *Manifest, opts Options) Result {
	result := Result{RepoName: repo.Name}

	if !repo.Present {
		result.Skipped = true
		return result
	}

	for _, rule := range manifest.Rules {
		action := distributeRule(repo.AbsPath, rule, opts)
		result.Actions = append(result.Actions, action)
	}

	for _, hook := range manifest.Hooks {
		action := distributeHook(repo.AbsPath, hook, opts)
		result.Actions = append(result.Actions, action)
	}

	for _, section := range manifest.ClaudeMD {
		action := distributeClaudeMD(repo.AbsPath, section, opts)
		result.Actions = append(result.Actions, action)
	}

	for _, link := range manifest.Symlinks {
		action := distributeSymlink(repo.AbsPath, link, opts)
		result.Actions = append(result.Actions, action)
	}

	if manifest.CustomBridge != nil {
		actions := distributeCustomBridge(repo.AbsPath, *manifest.CustomBridge, opts)
		result.Actions = append(result.Actions, actions...)
	}

	if len(manifest.RuntimeLinks) > 0 {
		shimDir := "_" + opts.PackName
		if manifest.CustomBridge != nil {
			shimDir = filepath.Dir(filepath.Clean(manifest.CustomBridge.UpstreamPath))
		}
		actions := distributeRuntimeLinks(repo.AbsPath, shimDir, manifest.RuntimeLinks, opts)
		result.Actions = append(result.Actions, actions...)
	}

	for _, file := range manifest.Files {
		action := distributeFile(repo.AbsPath, file, opts)
		result.Actions = append(result.Actions, action)
	}

	for _, line := range manifest.Gitignore {
		action := distributeGitignore(repo.AbsPath, line, opts)
		result.Actions = append(result.Actions, action)
	}

	return result
}

// RecordResults writes distribution results to the registry ledger.
func RecordResults(reg *pack.Registry, projectID, root, manifest string, results []Result, opts Options) {
	proj := reg.FindOrCreateProject(projectID)
	inst := proj.FindOrCreateInstallation(root, manifest)
	inst.LastSeen = time.Now().UTC().Format(time.RFC3339)

	for _, res := range results {
		if res.Skipped || res.Error != nil {
			continue
		}

		// Find or create repo entry
		var repoDistrib *pack.RepoDistribution
		for i := range inst.Repos {
			if inst.Repos[i].Name == res.RepoName {
				repoDistrib = &inst.Repos[i]
				break
			}
		}
		if repoDistrib == nil {
			inst.Repos = append(inst.Repos, pack.RepoDistribution{Name: res.RepoName})
			repoDistrib = &inst.Repos[len(inst.Repos)-1]
		}

		// Find subrepo path from results
		for _, r := range results {
			if r.RepoName == res.RepoName && !r.Skipped {
				// Path is set from the subrepo data
				break
			}
		}

		// Collect artifacts that were actually written
		var artifacts []pack.DistributedArtifact
		for _, action := range res.Actions {
			if action.Status == "wrote" || action.Status == "merged" || action.RecordReceipt {
				artifacts = append(artifacts, action.Artifact)
			}
		}

		if len(artifacts) == 0 {
			continue
		}

		// Update or create pack distribution entry
		var packDistrib *pack.PackDistribution
		for i := range repoDistrib.Packs {
			if repoDistrib.Packs[i].Pack == opts.PackName {
				packDistrib = &repoDistrib.Packs[i]
				break
			}
		}
		if packDistrib == nil {
			repoDistrib.Packs = append(repoDistrib.Packs, pack.PackDistribution{
				Pack:  opts.PackName,
				Scope: "project",
			})
			packDistrib = &repoDistrib.Packs[len(repoDistrib.Packs)-1]
		}

		packDistrib.Version = opts.PackVersion
		packDistrib.DistributedAt = time.Now().UTC().Format(time.RFC3339)
		packDistrib.Artifacts = artifacts
	}
}

// --- Per-artifact-type distribution logic ---

// distributeRule copies a rules file with ownership marker.
// Safety: skip if exists without marker (user-authored).
func distributeRule(repoRoot string, rule RuleArtifact, opts Options) Action {
	targetPath := filepath.Join(repoRoot, rule.Target)
	action := Action{
		Type: "rules",
		Path: rule.Target,
	}

	// Read source content
	sourcePath := filepath.Join(opts.PackRoot, rule.Source)
	sourceData, err := os.ReadFile(sourcePath)
	if err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read source: %v", err)
		return action
	}

	// Prepend ownership marker
	marker := fileMarker(opts.PackName, opts.PackVersion)
	content := marker + "\n" + string(sourceData)

	// Check if target exists
	existingData, err := os.ReadFile(targetPath)
	wantSum := sha256hex([]byte(content))
	if err == nil {
		// File exists. Without the marker it is the user's.
		if !strings.HasPrefix(string(existingData), markerPrefix) {
			action.Status = "skipped"
			action.Detail = "exists without sideshow marker (user-authored)"
			return action
		}
		// The marker says sideshow created it, not that it is unedited.
		// The receipt does: what sideshow last wrote, by checksum.
		onDisk := sha256hex(existingData)
		receipt := "sha256:" + wantSum
		would := ""
		if opts.DryRun {
			would = "would "
		}
		skip := func(detail string) Action {
			action.Status = "skipped"
			action.Detail = detail
			if opts.DryRun {
				action.Detail = "would skip: " + detail
			}
			return action
		}
		recorded, known := opts.PriorRuleChecksums[rule.Target]
		switch {
		case onDisk == wantSum && !known:
			// Sideshow's own bytes, no receipt yet: record one.
			action.Status = "skipped"
			action.Detail = would + "record receipt (unchanged)"
			if !opts.DryRun {
				action.Detail = "unchanged (receipt recorded)"
			}
			action.Artifact = pack.DistributedArtifact{Type: "rules", Path: rule.Target, Checksum: receipt}
			action.RecordReceipt = !opts.DryRun
			return action
		case onDisk == wantSum:
			// The bytes are what this run would write, whatever the receipt
			// says. A receipt that lags (a run wrote the new version and was
			// killed before the registry saved, or the user applied the update
			// by hand) is moved to the new sha, not read as an edit.
			action = skip("already current")
			action.Artifact = pack.DistributedArtifact{Type: "rules", Path: rule.Target, Checksum: receipt}
			action.RecordReceipt = !opts.DryRun
			return action
		case known && strings.TrimPrefix(recorded, "sha256:") != onDisk:
			// Edited since sideshow wrote it: keep the edit and the receipt.
			action = skip("modified since sideshow wrote it (user edit preserved)")
			action.Artifact = pack.DistributedArtifact{Type: "rules", Path: rule.Target, Checksum: recorded}
			action.RecordReceipt = !opts.DryRun
			return action
		case !known:
			// A marker, no receipt, and bytes this run would not write: sideshow
			// knows least here, so it leaves the file and records nothing.
			return skip("has a sideshow marker but no receipt; left as is; delete it to take the pack's version")
		}
		// Known receipt and unedited, but the pack's bytes moved: update.
	}

	if kerr := keepInside(repoRoot, targetPath, opts); kerr != nil {
		if recorded, known := opts.PriorRuleChecksums[rule.Target]; known {
			action.Artifact = pack.DistributedArtifact{Type: "rules", Path: rule.Target, Checksum: recorded}
			action.RecordReceipt = !opts.DryRun
		}
		return refuse(action, opts, kerr)
	}

	if opts.DryRun {
		if err == nil {
			action.Status = "wrote"
			action.Detail = "would update (sideshow-managed)"
		} else {
			action.Status = "wrote"
			action.Detail = "would create"
		}
		return action
	}

	// Create directory if needed
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("create dir: %v", err)
		return action
	}

	if err := atomicfile.WriteFile(targetPath, []byte(content), 0o644); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("write: %v", err)
		return action
	}

	action.Status = "wrote"
	action.Detail = "created"
	if existingData != nil {
		action.Detail = "updated (sideshow-managed)"
	}
	action.Artifact = pack.DistributedArtifact{
		Type:     "rules",
		Path:     rule.Target,
		Checksum: "sha256:" + sha256hex([]byte(content)),
	}
	return action
}

// distributeHook merges a hook into .claude/settings.json.
// Safety: parse JSON, merge into event array, skip duplicates.
//
// Claude Code's hook format is:
//
//	{
//	  "hooks": {
//	    "EventName": [
//	      {
//	        "matcher": "",
//	        "hooks": [
//	          {"type": "command", "command": "the command"}
//	        ]
//	      }
//	    ]
//	  }
//	}
//
// Each event has an array of rule groups. Each group has a matcher
// (pattern, empty = match all) and a hooks array. sideshow adds
// a new rule group with empty matcher and a _managed_by field.
func distributeHook(repoRoot string, hook HookArtifact, opts Options) Action {
	settingsPath := filepath.Join(repoRoot, ".claude", "settings.json")
	action := Action{
		Type: "hook",
		Path: ".claude/settings.json",
	}

	// Load existing settings
	existingData, readErr := os.ReadFile(settingsPath)
	var settings map[string]any

	if readErr == nil {
		if err := json.Unmarshal(existingData, &settings); err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("parse settings.json: %v (not touching it)", err)
			return action
		}
	} else if os.IsNotExist(readErr) {
		settings = make(map[string]any)
	} else {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read settings.json: %v", readErr)
		return action
	}

	// Navigate to hooks section
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = make(map[string]any)
		settings["hooks"] = hooks
	}

	eventList, _ := hooks[hook.Event].([]any)

	// Check for duplicate: scan all rule groups' hooks arrays for same command
	if hookExistsInEvent(eventList, hook.Command) {
		action.Status = "skipped"
		action.Detail = fmt.Sprintf("%s hook already exists", hook.Event)
		return action
	}

	if err := keepInside(repoRoot, settingsPath, opts); err != nil {
		return refuse(action, opts, err)
	}

	if opts.DryRun {
		action.Status = "merged"
		action.Detail = fmt.Sprintf("would add %s hook: %s", hook.Event, hook.Command)
		return action
	}

	// Add a new rule group in Claude Code's format
	newRuleGroup := map[string]any{
		"matcher": "",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": hook.Command,
			},
		},
		"_managed_by": hookManagedBy(opts.PackName),
	}
	eventList = append(eventList, newRuleGroup)
	hooks[hook.Event] = eventList

	// Create directory if needed
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("create .claude dir: %v", err)
		return action
	}

	// Write back
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("marshal settings: %v", err)
		return action
	}

	if err := atomicfile.WriteFile(settingsPath, append(data, '\n'), 0o644); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("write settings: %v", err)
		return action
	}

	action.Status = "merged"
	action.Detail = fmt.Sprintf("added %s hook: %s", hook.Event, hook.Command)
	action.Artifact = pack.DistributedArtifact{
		Type:    "hook",
		Event:   hook.Event,
		Command: hook.Command,
	}
	return action
}

// hookExistsInEvent checks whether a command already exists in an event's
// rule groups. Handles both the nested Claude Code format and flat format.
func hookExistsInEvent(eventList []any, command string) bool {
	for _, entry := range eventList {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}

		// Nested format: rule group with "hooks" array
		if innerHooks, ok := m["hooks"].([]any); ok {
			for _, h := range innerHooks {
				if hm, ok := h.(map[string]any); ok {
					if cmd, _ := hm["command"].(string); cmd == command {
						return true
					}
				}
			}
		}

		// Flat format (legacy/simple): direct "command" key
		if cmd, _ := m["command"].(string); cmd == command {
			return true
		}
	}
	return false
}

// distributeClaudeMD injects a section into CLAUDE.md using markers.
// Safety: only modifies content between markers, appends if no markers.
func distributeClaudeMD(repoRoot string, section ClaudeMDArtifact, opts Options) Action {
	claudeMDPath := filepath.Join(repoRoot, "CLAUDE.md")
	action := Action{
		Type: "claude_md",
		Path: "CLAUDE.md",
	}

	// Read source content
	sourcePath := filepath.Join(opts.PackRoot, section.Source)
	sourceData, err := os.ReadFile(sourcePath)
	if err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read source: %v", err)
		return action
	}

	begin := sectionBegin(section.ID)
	end := sectionEnd(section.ID)
	injected := begin + "\n" + string(sourceData) + "\n" + end

	// Read existing CLAUDE.md
	existingData, readErr := os.ReadFile(claudeMDPath)

	if readErr != nil && !os.IsNotExist(readErr) {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read CLAUDE.md: %v", readErr)
		return action
	}

	if err := keepInside(repoRoot, claudeMDPath, opts); err != nil {
		if readErr == nil && strings.Contains(string(existingData), injected) {
			action.Status = "skipped"
			action.Detail = fmt.Sprintf("section %s already current", section.ID)
			return action
		}
		return refuse(action, opts, err)
	}

	var newContent string

	if readErr == nil {
		existing := string(existingData)

		// Check for existing markers
		beginIdx := strings.Index(existing, begin)
		endIdx := strings.Index(existing, end)

		if beginIdx >= 0 && endIdx > beginIdx {
			// Replace between markers
			newContent = existing[:beginIdx] + injected + existing[endIdx+len(end):]
			if opts.DryRun {
				action.Status = "wrote"
				action.Detail = fmt.Sprintf("would update section %s (markers exist)", section.ID)
				return action
			}
		} else {
			// Append
			newContent = strings.TrimRight(existing, "\n") + "\n\n" + injected + "\n"
			if opts.DryRun {
				action.Status = "wrote"
				action.Detail = fmt.Sprintf("would append section %s", section.ID)
				return action
			}
		}
	} else {
		// Create new file
		newContent = injected + "\n"
		if opts.DryRun {
			action.Status = "wrote"
			action.Detail = fmt.Sprintf("would create CLAUDE.md with section %s", section.ID)
			return action
		}
	}

	if err := atomicfile.WriteFile(claudeMDPath, []byte(newContent), 0o644); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("write CLAUDE.md: %v", err)
		return action
	}

	action.Status = "wrote"
	action.Detail = fmt.Sprintf("injected section %s", section.ID)
	action.Artifact = pack.DistributedArtifact{
		Type:      "claude_md",
		SectionID: section.ID,
	}
	return action
}

// distributeSymlink creates a symlink in the repo.
// Safety: skip if exists and correct, report if wrong target or regular file.
func distributeSymlink(repoRoot string, link SymlinkArtifact, opts Options) Action {
	linkPath := filepath.Join(repoRoot, link.Path)
	action := Action{
		Type: "symlink",
		Path: link.Path,
	}

	// Check existing state
	info, lstatErr := os.Lstat(linkPath)

	if lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			// It's a symlink — check target
			target, err := os.Readlink(linkPath)
			if err == nil && target == link.Target {
				action.Status = "skipped"
				action.Detail = "symlink already correct"
				return action
			}
			action.Status = "conflict"
			action.Detail = fmt.Sprintf("symlink exists but points to %q (expected %q)", target, link.Target)
			return action
		}
		// Regular file at that path
		action.Status = "conflict"
		action.Detail = "regular file exists at symlink path"
		return action
	}

	if err := keepInside(repoRoot, linkPath, opts); err != nil {
		return refuse(action, opts, err)
	}

	if opts.DryRun {
		action.Status = "wrote"
		action.Detail = fmt.Sprintf("would create symlink %s → %s", link.Path, link.Target)
		return action
	}

	// Create parent directory if needed
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("create dir: %v", err)
		return action
	}

	if err := os.Symlink(link.Target, linkPath); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("create symlink: %v", err)
		return action
	}

	action.Status = "wrote"
	action.Detail = fmt.Sprintf("created %s → %s", link.Path, link.Target)
	action.Artifact = pack.DistributedArtifact{
		Type:   "symlink",
		Path:   link.Path,
		Target: link.Target,
	}
	return action
}

// distributeCustomBridge wires the per-repo customization bridge:
// a checked-in customization dir (per_repo_dir) reachable through a
// symlink at upstream_path inside the gitignored pack shim dir, so
// upstream customization tooling (e.g. bmad-customize) writes into
// tracked territory that survives pack version switches.
// See docs/customization-bridge.md.
//
// Safety: never touches existing customization content; symlink
// conflicts (regular file, wrong target) are reported not repaired.
func distributeCustomBridge(repoRoot string, bridge CustomBridgeArtifact, opts Options) []Action {
	upstream := filepath.Clean(bridge.UpstreamPath)
	perRepo := filepath.Clean(bridge.PerRepoDir)
	shimDir := filepath.Dir(upstream)

	if filepath.IsAbs(upstream) || filepath.IsAbs(perRepo) ||
		strings.HasPrefix(upstream, "..") || strings.HasPrefix(perRepo, "..") ||
		upstream == "." || perRepo == "." || shimDir == "." {
		return []Action{{
			Type:   "custom_bridge",
			Path:   bridge.UpstreamPath,
			Status: "error",
			Detail: "invalid custom_bridge paths: upstream_path and per_repo_dir must be relative, inside the repo, and upstream_path must have a parent shim dir",
		}}
	}

	relTarget, err := filepath.Rel(shimDir, perRepo)
	if err != nil {
		return []Action{{
			Type:   "custom_bridge",
			Path:   bridge.UpstreamPath,
			Status: "error",
			Detail: fmt.Sprintf("resolve symlink target: %v", err),
		}}
	}

	var actions []Action

	// 1. Per-repo customization dir (checked in). Create if absent —
	// seeded from the pack's custom/ template when the pack ships one
	// (bmad 6.4+ ships the four-file TOML scaffold), .gitkeep otherwise.
	// Existing content is the user's data — never touched.
	perRepoAbs := filepath.Join(repoRoot, perRepo)
	templateDir := filepath.Join(opts.PackRoot, "custom")
	dirAction := Action{Type: "custom_bridge", Path: perRepo + "/"}
	if _, statErr := os.Stat(perRepoAbs); statErr == nil {
		dirAction.Status = "skipped"
		dirAction.Detail = "per-repo customization dir already exists (left untouched)"
	} else if !os.IsNotExist(statErr) {
		dirAction.Status = "error"
		dirAction.Detail = fmt.Sprintf("stat %s: %v", perRepo, statErr)
	} else if kerr := keepInside(repoRoot, perRepoAbs, opts); kerr != nil {
		dirAction = refuse(dirAction, opts, kerr)
	} else if opts.DryRun {
		dirAction.Status = "wrote"
		if hasTemplateContent(templateDir) {
			dirAction.Detail = "would create per-repo customization dir (seeded from pack custom/ template)"
		} else {
			dirAction.Detail = "would create per-repo customization dir (+ .gitkeep)"
		}
	} else if mkErr := os.MkdirAll(perRepoAbs, 0o755); mkErr != nil {
		dirAction.Status = "error"
		dirAction.Detail = fmt.Sprintf("create dir: %v", mkErr)
	} else if seeded, seedErr := seedCustomTemplate(templateDir, perRepoAbs); seedErr != nil {
		dirAction.Status = "error"
		dirAction.Detail = fmt.Sprintf("seed from pack custom/ template: %v", seedErr)
	} else if seeded > 0 {
		dirAction.Status = "wrote"
		dirAction.Detail = fmt.Sprintf("created per-repo customization dir (seeded %d file(s) from pack custom/ template)", seeded)
	} else if wErr := os.WriteFile(filepath.Join(perRepoAbs, ".gitkeep"), nil, 0o644); wErr != nil {
		dirAction.Status = "error"
		dirAction.Detail = fmt.Sprintf("write .gitkeep: %v", wErr)
	} else {
		dirAction.Status = "wrote"
		dirAction.Detail = "created per-repo customization dir (+ .gitkeep)"
	}
	actions = append(actions, dirAction)

	// 2. Bridge symlink (creates the shim dir as its parent). Reuses the
	// symlink primitive's conflict semantics: wrong target or regular
	// file at the path is reported, never replaced.
	actions = append(actions, distributeSymlink(repoRoot, SymlinkArtifact{
		Path:   upstream,
		Target: relTarget,
	}, opts))

	// 3. Gitignore the shim dir. Idempotent append; packs that already
	// declare the same line in distribute.gitignore dedupe here.
	actions = append(actions, distributeGitignore(repoRoot, "/"+shimDir+"/", opts))

	return actions
}

// distributeRuntimeLinks creates the read-surface symlinks a pack's
// runtime expects at {project-root}/<shim>/ (aae-orc-rpnd; sideshow#52).
// Every link routes through the store's `current` pointer so version
// flips keep working. Safety: a link whose target does not exist in the
// active version is REFUSED (a dangling link is worse than a missing
// one); existing files/dirs/foreign symlinks are reported, never
// replaced. The store itself is read-only (finding-074), so upstream
// write attempts through these links fail loudly.
func distributeRuntimeLinks(repoRoot, shimDir string, links []RuntimeLink, opts Options) []Action {
	var actions []Action
	currentRoot := filepath.Join(pack.PacksDir(), opts.PackName, "current")

	for _, l := range links {
		linkRel := filepath.Join(shimDir, filepath.Clean(l.Link))
		action := Action{Type: "runtime_link", Path: linkRel}

		if filepath.IsAbs(l.Link) || filepath.IsAbs(l.Target) ||
			strings.HasPrefix(filepath.Clean(l.Link), "..") ||
			strings.HasPrefix(filepath.Clean(l.Target), "..") {
			action.Status = "error"
			action.Detail = "invalid runtime_link: link and target must be relative, inside shim and pack"
			actions = append(actions, action)
			continue
		}

		target := filepath.Join(currentRoot, filepath.Clean(l.Target))
		if _, err := os.Stat(target); err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("target %s not present in active pack version — refusing to create a dangling link", l.Target)
			actions = append(actions, action)
			continue
		}

		linkPath := filepath.Join(repoRoot, linkRel)
		if info, lstatErr := os.Lstat(linkPath); lstatErr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				existing, _ := os.Readlink(linkPath)
				if existing == target {
					action.Status = "skipped"
					action.Detail = "runtime link already correct"
				} else {
					action.Status = "conflict"
					action.Detail = fmt.Sprintf("symlink exists but points to %q (expected %q)", existing, target)
				}
			} else {
				action.Status = "conflict"
				action.Detail = "real file or directory exists at runtime-link path (per-project install?) — left untouched"
			}
			actions = append(actions, action)
			continue
		}

		if err := keepInside(repoRoot, linkPath, opts); err != nil {
			actions = append(actions, refuse(action, opts, err))
			continue
		}

		if opts.DryRun {
			action.Status = "wrote"
			action.Detail = fmt.Sprintf("would link %s → %s", linkRel, target)
			actions = append(actions, action)
			continue
		}

		if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("create shim dir: %v", err)
			actions = append(actions, action)
			continue
		}
		if err := os.Symlink(target, linkPath); err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("create symlink: %v", err)
			actions = append(actions, action)
			continue
		}

		action.Status = "wrote"
		action.Detail = fmt.Sprintf("linked %s → %s", linkRel, target)
		action.Artifact = pack.DistributedArtifact{
			Type:   "symlink",
			Path:   linkRel,
			Target: target,
		}
		actions = append(actions, action)
	}

	return actions
}

// hasTemplateContent reports whether a pack ships a non-empty custom/
// template directory.
func hasTemplateContent(templateDir string) bool {
	entries, err := os.ReadDir(templateDir)
	return err == nil && len(entries) > 0
}

// seedCustomTemplate copies the pack's custom/ template tree into the
// freshly created per-repo customization dir. Returns the number of
// files copied; (0, nil) when the pack ships no template.
func seedCustomTemplate(templateDir, destDir string) (int, error) {
	if !hasTemplateContent(templateDir) {
		return 0, nil
	}
	count := 0
	err := filepath.WalkDir(templateDir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, relErr := filepath.Rel(templateDir, path)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(destDir, rel)
		if _, err := repopath.Resolve(destDir, target, nil); err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if writeErr := atomicfile.WriteFile(target, data, 0o644); writeErr != nil {
			return writeErr
		}
		count++
		return nil
	})
	return count, err
}

// distributeGitignore appends a line to .gitignore if missing.
// Safety: never removes or reorders lines.
func distributeGitignore(repoRoot string, line string, opts Options) Action {
	giPath := filepath.Join(repoRoot, ".gitignore")
	action := Action{
		Type: "gitignore",
		Path: ".gitignore",
	}

	existing, err := os.ReadFile(giPath)
	if err != nil && !os.IsNotExist(err) {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read .gitignore: %v", err)
		return action
	}

	// Check if line already present
	if err == nil {
		for _, existingLine := range strings.Split(string(existing), "\n") {
			if strings.TrimSpace(existingLine) == strings.TrimSpace(line) {
				action.Status = "skipped"
				action.Detail = "line already present"
				return action
			}
		}
	}

	if err := keepInside(repoRoot, giPath, opts); err != nil {
		return refuse(action, opts, err)
	}

	if opts.DryRun {
		action.Status = "wrote"
		action.Detail = fmt.Sprintf("would append %q", line)
		return action
	}

	// Append the line
	content := string(existing)
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += line + "\n"

	if err := atomicfile.WriteFile(giPath, []byte(content), 0o644); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("write .gitignore: %v", err)
		return action
	}

	action.Status = "wrote"
	action.Detail = fmt.Sprintf("appended %q", line)
	action.Artifact = pack.DistributedArtifact{
		Type: "gitignore",
		Line: line,
	}
	return action
}

// distributeFile places an arbitrary file at a repo-relative path.
//
// Ownership is decided by comparing the on-disk content against the checksum
// recorded when sideshow last wrote this path (opts.PriorChecksums), because a
// file artifact carries no in-file marker. Four cases:
//
//	absent                          -> write ("created")
//	present, hash == recorded       -> sideshow's, unmodified: refresh or skip
//	present, hash != recorded       -> user edited it: SKIP, report drift
//	present, no record              -> not ours: SKIP, user-authored
//
// The third case is the one the marker model gets wrong. distributeRule
// overwrites whenever it sees its marker, so a user edit to a managed rule file
// is lost silently. Here an edit is detected and preserved.
func distributeFile(repoRoot string, file FileArtifact, opts Options) Action {
	action := Action{Type: "files", Path: file.Target}

	if file.Source == "" || file.Target == "" {
		action.Status = "error"
		action.Detail = "file artifact needs both source and target"
		return action
	}
	// A target must stay inside the repo. `..` would let a pack write anywhere
	// on the filesystem, and unlike the typed artifacts this path is arbitrary.
	cleaned := filepath.Clean(file.Target)
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		action.Status = "error"
		action.Detail = "target escapes the repo root"
		return action
	}

	sourcePath := filepath.Join(opts.PackRoot, file.Source)
	sourceData, err := os.ReadFile(sourcePath)
	if err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("read source: %v", err)
		return action
	}
	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("stat source: %v", err)
		return action
	}
	// Only the owner's execute bit of the source counts: the store freezes
	// packs read-only, so the other bits say nothing about the file placed.
	executable := sourceInfo.Mode()&0o100 != 0

	sourceSum := sha256hex(sourceData)
	action.Artifact = pack.DistributedArtifact{
		Type:     "files",
		Path:     file.Target,
		Checksum: "sha256:" + sourceSum,
	}

	targetPath := filepath.Join(repoRoot, cleaned)
	// refused keeps the receipt of what sideshow last wrote, so a later run
	// that is allowed the path can still tell its own bytes from an edit.
	refused := func(err error) Action {
		recorded, known := opts.PriorChecksums[file.Target]
		action.RecordReceipt = known && !opts.DryRun
		if known {
			action.Artifact.Checksum = recorded
		}
		return refuse(action, opts, err)
	}
	existing, readErr := os.ReadFile(targetPath)
	switch {
	case readErr != nil && !os.IsNotExist(readErr):
		action.Status = "error"
		action.Detail = fmt.Sprintf("read target: %v", readErr)
		return action

	case readErr == nil:
		onDisk := sha256hex(existing)
		recorded, known := opts.PriorChecksums[file.Target]
		switch {
		case !known:
			// Known limit, not fixed here: a first write whose registry save
			// fails leaves no receipt, so that file reads as user-authored from
			// then on. That is safe; deleting the file takes the pack's version.
			action.Status = "skipped"
			action.Detail = "exists and sideshow has no record of writing it (user-authored)"
			return action
		case onDisk == sourceSum:
			// The bytes are what the pack ships and sideshow has a receipt, so
			// whatever the receipt holds, this is not an edit: a receipt that
			// lags (a run wrote the new version and was killed before the
			// registry saved, or the user applied the update by hand) is moved
			// to the pack's sha. Unlike a rule, a file has no marker, so this
			// holds only for a known receipt: with none, equal bytes prove
			// equality and nothing more, and the case above leaves it alone.
			action.RecordReceipt = !opts.DryRun
			mode, wrong, err := correctedMode(targetPath, executable)
			kerr := keepInside(repoRoot, targetPath, opts)
			switch {
			case err != nil:
				action.Status = "error"
				action.Detail = fmt.Sprintf("stat target: %v", err)
			case !wrong:
				action.Status = "skipped"
				action.Detail = "already current"
			case kerr != nil:
				return refused(kerr)
			case opts.DryRun:
				action.Status = "wrote"
				action.Detail = "would correct mode"
			default:
				action.Status = "wrote"
				action.Detail = "corrected mode"
				if err := os.Chmod(targetPath, mode); err != nil {
					action.Status = "error"
					action.Detail = fmt.Sprintf("correct mode: %v", err)
				}
			}
			return action
		case strings.TrimPrefix(recorded, "sha256:") != onDisk:
			action.Status = "skipped"
			action.Detail = "modified since sideshow wrote it (user edit preserved)"
			// Keep the receipt of what sideshow wrote, not the pack's current
			// bytes, so the edit is still read as an edit on the next run.
			action.Artifact.Checksum = recorded
			action.RecordReceipt = !opts.DryRun
			return action
		}
	}

	// An existing file keeps its other bits; only execute may need to follow
	// the source.
	var newMode os.FileMode
	var modeWrong bool
	if readErr == nil {
		newMode, modeWrong, err = correctedMode(targetPath, executable)
		if err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("stat target: %v", err)
			return action
		}
	}

	if err := keepInside(repoRoot, targetPath, opts); err != nil {
		return refused(err)
	}

	if opts.DryRun {
		action.Status = "wrote"
		if readErr == nil {
			action.Detail = "would update (sideshow-managed, unmodified)"
			if modeWrong {
				action.Detail += ", would correct mode"
			}
		} else {
			action.Detail = "would create"
		}
		return action
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("create dir: %v", err)
		return action
	}
	// Verbatim. No marker, no trailing newline fixup: the pack ships the bytes
	// the consumer needs to parse.
	perm := os.FileMode(0o644)
	if executable {
		perm = 0o755
	}
	if err := atomicfile.WriteFile(targetPath, sourceData, perm); err != nil {
		action.Status = "error"
		action.Detail = fmt.Sprintf("write: %v", err)
		return action
	}
	// WriteFile keeps the permission bits of a file it replaces and drops
	// setuid, setgid and sticky; the correction must not put those back.
	if modeWrong {
		if err := os.Chmod(targetPath, newMode.Perm()); err != nil {
			action.Status = "error"
			action.Detail = fmt.Sprintf("correct mode: %v", err)
			return action
		}
	}

	action.Status = "wrote"
	action.Detail = "created"
	if readErr == nil {
		action.Detail = "updated (sideshow-managed, unmodified)"
	}
	return action
}

// correctedMode reports the mode an existing target should have and whether it
// differs from the one it has. Only execute bits move: an executable source
// adds execute wherever read is set, any other source removes it, and every
// other bit stays, so a file a user made private is not opened up. A symlinked
// target is left alone, since its mode belongs to whatever it points at.
func correctedMode(path string, executable bool) (os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, false, nil
	}
	have := info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	want := have &^ 0o111
	if executable {
		want = have | (have&0o444)>>2
	}
	return want, want != have, nil
}

// PriorChecksums returns the checksums recorded for file artifacts the last time
// sideshow distributed packName into repoName, keyed by repo-relative path. It
// is the read side of what RecordResults writes. An absent record yields an
// empty map, which distributeFile treats as "own nothing".
func PriorChecksums(reg *pack.Registry, projectID, root, manifest, repoName, packName string) map[string]string {
	return priorChecksumsOfType("files", reg, projectID, root, manifest, repoName, packName)
}

// priorChecksumsOfType reads the receipts of one artifact type. Each type
// has its own map, so a rule and a file at the same path never read each
// other's receipt.
func priorChecksumsOfType(typ string, reg *pack.Registry, projectID, root, manifest, repoName, packName string) map[string]string {
	out := map[string]string{}
	if reg == nil {
		return out
	}
	proj := reg.FindProject(projectID)
	if proj == nil {
		return out
	}
	for _, inst := range proj.Installations {
		if inst.Root != root || inst.Manifest != manifest {
			continue
		}
		for _, repo := range inst.Repos {
			if repo.Name != repoName {
				continue
			}
			for _, pd := range repo.Packs {
				if pd.Pack != packName {
					continue
				}
				for _, a := range pd.Artifacts {
					if a.Type == typ && a.Path != "" && a.Checksum != "" {
						out[a.Path] = a.Checksum
					}
				}
			}
		}
	}
	return out
}

func sha256hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// PriorRuleChecksums returns the checksums recorded for rules artifacts the
// last time sideshow wrote them, keyed by repo-relative path. It is the
// rules counterpart of PriorChecksums and reads only rules entries.
func PriorRuleChecksums(reg *pack.Registry, projectID, root, manifest, repoName, packName string) map[string]string {
	return priorChecksumsOfType("rules", reg, projectID, root, manifest, repoName, packName)
}
