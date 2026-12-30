package enable

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/ledger"
	"github.com/ArcavenAE/sideshow/internal/repopath"
)

// moveOutside moves repo/rel to a folder outside the repo and leaves a link to
// it at repo/rel. It returns where it went.
func moveOutside(t *testing.T, repo, rel string) string {
	t.Helper()
	from := filepath.Join(repo, filepath.FromSlash(rel))
	to := filepath.Join(t.TempDir(), filepath.Base(from))
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, from); err != nil {
		t.Fatal(err)
	}
	return to
}

// refusedOutside fails unless err is the outside-the-project refusal.
func refusedOutside(t *testing.T, err error) {
	t.Helper()
	var outside *repopath.OutsideError
	if !errors.As(err, &outside) {
		t.Fatalf("err = %v, want a refusal of a write outside the project", err)
	}
}

func unchanged(t *testing.T, name, dir string, before map[string]string) {
	t.Helper()
	if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
		t.Errorf("%s changed by a refused run:\nbefore %v\nafter  %v", name, before, after)
	}
}

func noLedger(t *testing.T, opts Options) {
	t.Helper()
	if _, err := os.Lstat(opts.LedgerPath); !os.IsNotExist(err) {
		t.Errorf("a ledger was written by a refused run (lstat: %v)", err)
	}
}

func TestEnableRefusesLinkedHarness(t *testing.T) {
	for _, scope := range []bindings.RepoScope{bindings.ScopeLocal, bindings.ScopeProject} {
		t.Run(string(scope), func(t *testing.T) {
			repo, store := writeRepo(t), writeStore(t)
			outside := moveOutside(t, repo, ".claude/skills")
			opts := baseOpts(t, repo, store)
			opts.Scope = scope
			before, beforeOutside := snapshot(t, repo), snapshot(t, outside)

			refusedOutside(t, Enable(opts))
			unchanged(t, "repo", repo, before)
			unchanged(t, "outside folder", outside, beforeOutside)
			noLedger(t, opts)

			opts.AllowOutside = []string{outside}
			if err := Enable(opts); err != nil {
				t.Fatalf("enable with the folder allowed: %v", err)
			}
		})
	}
}

func TestEnableRefusalWritesNothing(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	outside := filepath.Dir(moveOutside(t, repo, ".claude/settings.local.json"))
	opts := baseOpts(t, repo, store)
	before, beforeOutside := snapshot(t, repo), snapshot(t, outside)

	refusedOutside(t, Enable(opts))
	unchanged(t, "repo", repo, before)
	unchanged(t, "outside folder", outside, beforeOutside)
	noLedger(t, opts)
}

func TestDisableStaysInsideTheProject(t *testing.T) {
	for _, c := range []struct {
		scope bindings.RepoScope
		rel   string
	}{
		{bindings.ScopeLocal, ".claude/skills"},
		{bindings.ScopeLocal, ".claude/settings.local.json"},
		{bindings.ScopeProject, ".claude/skills"},
		{bindings.ScopeProject, ".claude/agents"},
		{bindings.ScopeProject, ".claude/settings.json"},
	} {
		rel := c.rel
		t.Run(string(c.scope)+" "+rel, func(t *testing.T) {
			repo, store := writeRepo(t), writeStore(t)
			opts := baseOpts(t, repo, store)
			opts.Scope = c.scope
			if err := Enable(opts); err != nil {
				t.Fatal(err)
			}
			moved := moveOutside(t, repo, rel)
			outside := filepath.Dir(moved)
			before, beforeOutside := snapshot(t, repo), snapshot(t, outside)
			ledgerBefore, err := os.ReadFile(opts.LedgerPath)
			if err != nil {
				t.Fatal(err)
			}

			refusedOutside(t, Disable(opts))
			unchanged(t, "repo", repo, before)
			unchanged(t, "outside folder", outside, beforeOutside)
			if after, err := os.ReadFile(opts.LedgerPath); err != nil || string(after) != string(ledgerBefore) {
				t.Errorf("ledger changed by a refused disable (%v)", err)
			}

			opts.AllowOutside = []string{moved}
			if err := Disable(opts); err != nil {
				t.Fatalf("disable with the path allowed: %v", err)
			}
		})
	}
}

// The links sideshow makes into its store are meant to leave the project.
func TestEnableAndDisableInLocalScopeNeedNoFlag(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	opts := baseOpts(t, repo, store)
	if err := Enable(opts); err != nil {
		t.Fatal(err)
	}
	var outside *repopath.OutsideError
	if err := Enable(opts); errors.As(err, &outside) {
		t.Errorf("a second enable was refused as outside the project: %v", err)
	}
	if err := Disable(opts); err != nil {
		t.Fatalf("disable: %v", err)
	}
}

func TestActivateRefusesLinkedSettings(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	opts := baseOpts(t, repo, store)
	if err := Enable(opts); err != nil {
		t.Fatal(err)
	}
	moved := moveOutside(t, repo, ".claude/settings.local.json")
	outside := filepath.Dir(moved)
	before := snapshot(t, outside)

	refusedOutside(t, Activate(opts, ""))
	unchanged(t, "outside folder", outside, before)

	allowed := opts
	allowed.AllowOutside = []string{moved}
	if err := Activate(allowed, ""); err != nil {
		t.Fatalf("activate with the file allowed: %v", err)
	}
	// An activate or deactivate with nothing to write is not refused.
	if err := Activate(opts, ""); err != nil {
		t.Errorf("activate with nothing to change: %v", err)
	}
	before = snapshot(t, outside)
	refusedOutside(t, Deactivate(opts))
	unchanged(t, "outside folder", outside, before)
	if err := Deactivate(allowed); err != nil {
		t.Fatalf("deactivate with the file allowed: %v", err)
	}
}

func TestEnableAndDisableRefuseALinkedPluginsFolder(t *testing.T) {
	t.Run("enable", func(t *testing.T) {
		repo, store := writeRepo(t), writeStore(t)
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(repo, "plugins")); err != nil {
			t.Fatal(err)
		}
		opts := baseOpts(t, repo, store)
		before := snapshot(t, repo)

		refusedOutside(t, Enable(opts))
		unchanged(t, "repo", repo, before)
		unchanged(t, "outside folder", outside, map[string]string{})
		noLedger(t, opts)
	})
	t.Run("disable", func(t *testing.T) {
		repo, store := writeRepo(t), writeStore(t)
		opts := baseOpts(t, repo, store)
		if err := Enable(opts); err != nil {
			t.Fatal(err)
		}
		outside := moveOutside(t, repo, "plugins")
		before, beforeOutside := snapshot(t, repo), snapshot(t, outside)

		refusedOutside(t, Disable(opts))
		unchanged(t, "repo", repo, before)
		unchanged(t, "outside folder", outside, beforeOutside)

		opts.AllowOutside = []string{outside}
		if err := Disable(opts); err != nil {
			t.Fatalf("disable with the folder allowed: %v", err)
		}
	})
}

func TestEnableRefusesASettingsLinkThatPointsAtNothing(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	settings := filepath.Join(repo, ".claude", "settings.local.json")
	if err := os.Rename(settings, filepath.Join(t.TempDir(), "kept.json")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "absent.json")
	if err := os.Symlink(target, settings); err != nil {
		t.Fatal(err)
	}
	opts := baseOpts(t, repo, store)
	opts.AllowOutside = []string{filepath.Dir(target)}

	var missing *repopath.MissingTargetError
	if err := Enable(opts); !errors.As(err, &missing) {
		t.Errorf("err = %v, want a refusal of a link that points at nothing", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("the missing target was created (lstat: %v)", err)
	}
	noLedger(t, opts)
}

func TestOneAllowedFolderCoversTheWholeHarnessFolder(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	outside := moveOutside(t, repo, ".claude")
	opts := baseOpts(t, repo, store)
	before := snapshot(t, outside)

	refusedOutside(t, Enable(opts))
	unchanged(t, "outside folder", outside, before)

	opts.AllowOutside = []string{outside}
	if err := Enable(opts); err != nil {
		t.Fatalf("enable with the folder allowed: %v", err)
	}
}

// linkFolder leaves a link at repo/rel to an empty folder outside the repo.
func linkFolder(t *testing.T, repo, rel string) string {
	t.Helper()
	outside, path := t.TempDir(), filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err == nil {
		if err := os.Rename(path, filepath.Join(t.TempDir(), "aside")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	return outside
}

func storeFile(t *testing.T, store, rel string) {
	t.Helper()
	path := filepath.Join(store, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: x\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnableChecksTheNamesItWritesUnder(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	storeFile(t, store, "agents/orchestrator/planner.md")
	outside := linkFolder(t, repo, ".claude/agents/vsdd-orchestrator")
	opts := baseOpts(t, repo, store)
	refusedOutside(t, Enable(opts))
	noLedger(t, opts)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("outside folder holds %v (%v), want nothing", entries, err)
	}
}

func TestEnableIgnoresANameItDoesNotWrite(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	storeFile(t, store, "agents/orchestrator/planner.md")
	linkFolder(t, repo, ".claude/agents/orchestrator")
	if err := Enable(baseOpts(t, repo, store)); err != nil {
		t.Fatalf("enable refused for a folder it does not write: %v", err)
	}
}

func TestEnableChecksTheReplacementSkillFolder(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	if err := os.Rename(filepath.Join(store, "skills", "jira"), filepath.Join(t.TempDir(), "aside")); err != nil {
		t.Fatal(err)
	}
	storeFile(t, store, "skills/activate/SKILL.md")
	linkFolder(t, repo, ".claude/skills")
	opts := baseOpts(t, repo, store)
	refusedOutside(t, Enable(opts))
	noLedger(t, opts)
}

func TestDisableRetiresTheRowWhenTheRepoIsGone(t *testing.T) {
	repo, store := writeRepo(t), writeStore(t)
	opts := baseOpts(t, repo, store)
	if err := Enable(opts); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repo, filepath.Join(t.TempDir(), "aside")); err != nil {
		t.Fatal(err)
	}
	if err := Disable(opts); err != nil {
		t.Fatalf("disable with the repo folder gone: %v", err)
	}
	led, err := ledger.Load(opts.LedgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if row := led.RepoRow(repo, opts.Pack); row != nil {
		t.Errorf("row still present: %+v", row)
	}
	if _, err := os.Lstat(repo); !os.IsNotExist(err) {
		t.Errorf("the repo folder was made again (%v)", err)
	}
}
