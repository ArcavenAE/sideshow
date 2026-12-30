package adopt

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/bindings"

	"github.com/ArcavenAE/sideshow/internal/repopath"
)

// linkOutside replaces repo/rel, made if absent, with a link to a copy of it
// outside the repo.
func linkOutside(t *testing.T, repo, rel, content string) string {
	t.Helper()
	from := filepath.Join(repo, filepath.FromSlash(rel))
	to := filepath.Join(t.TempDir(), filepath.Base(from))
	mustWrite(t, filepath.Dir(to), filepath.Base(to), content, 0o644)
	if err := os.MkdirAll(filepath.Dir(from), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, from); err != nil {
		t.Fatal(err)
	}
	return to
}

func refusedOutside(t *testing.T, err error) {
	t.Helper()
	var outside *repopath.OutsideError
	if !errors.As(err, &outside) {
		t.Fatalf("err = %v, want a refusal of a write outside the project", err)
	}
}

func TestAdoptRefusesLinkedSettings(t *testing.T) {
	opts, repo, _ := fixture(t, "project")
	moved := linkOutside(t, repo, ".claude/settings.local.json", "{}\n")
	before, beforeOutside := snapshotDir(t, repo), snapshotDir(t, filepath.Dir(moved))

	dry := opts
	dry.DryRun = true
	out, err := captureStdout(t, func() error { _, derr := Adopt(dry); return derr })
	refusedOutside(t, err)
	if !strings.Contains(out, "would refuse: ") {
		t.Errorf("dry run output does not say it would refuse:\n%s", out)
	}
	_, err = Adopt(opts)
	refusedOutside(t, err)
	if !reflect.DeepEqual(before, snapshotDir(t, repo)) || !reflect.DeepEqual(beforeOutside, snapshotDir(t, filepath.Dir(moved))) {
		t.Error("a refused adopt changed files")
	}
	if _, err := os.Lstat(opts.LedgerPath); !os.IsNotExist(err) {
		t.Errorf("a ledger was written by a refused adopt (lstat: %v)", err)
	}

	opts.AllowOutside = []string{moved}
	if _, err := Adopt(opts); err != nil {
		t.Fatalf("adopt with the file allowed: %v", err)
	}
}

// A refusal for a binding folder comes before the suppression is written, not
// from enable after it.
func TestAdoptRefusesLinkedHarnessBeforeSuppressing(t *testing.T) {
	opts, repo, _ := fixture(t, "project")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	_, err := Adopt(opts)
	refusedOutside(t, err)
	if strings.Contains(err.Error(), "rolled back") {
		t.Errorf("refused only after writing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".claude", "settings.local.json")); !os.IsNotExist(err) {
		t.Errorf("suppression file exists after a refused adopt (lstat: %v)", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("outside folder holds %v (%v), want nothing", entries, err)
	}
	if _, err := os.Lstat(opts.LedgerPath); !os.IsNotExist(err) {
		t.Errorf("a ledger was written by a refused adopt (lstat: %v)", err)
	}
}

func TestMigrateRefusesBeforeAnyWrite(t *testing.T) {
	s := newMigrateScene(t)
	moved := linkOutside(t, s.target, ".claude/settings.local.json", "{}\n")
	userSettings := filepath.Join(s.opts.ConfigDir, "settings.json")
	before, err := os.ReadFile(userSettings)
	if err != nil {
		t.Fatal(err)
	}

	s.opts.Consented = true
	out, err := MigrateUserScope(s.opts)
	if err == nil || out == nil || !strings.Contains(strings.Join(out.Blockers, "\n"), "--allow-outside") {
		t.Fatalf("migrate: err = %v, outcome = %+v; want a blocker naming --allow-outside", err, out)
	}
	if after, err := os.ReadFile(userSettings); err != nil || string(after) != string(before) {
		t.Errorf("user settings changed by a refused migration (%v)", err)
	}
	for _, plan := range out.Repos {
		if plan.SettingsPath == "" || strings.HasPrefix(plan.SettingsPath, s.target+string(os.PathSeparator)) {
			continue
		}
		if data, err := os.ReadFile(plan.SettingsPath); err == nil && strings.Contains(string(data), "true") {
			t.Errorf("another repo was pinned by a refused migration: %s", plan.SettingsPath)
		}
	}

	s.opts.AllowOutside = []string{moved}
	if _, err := MigrateUserScope(s.opts); err != nil {
		t.Fatalf("migrate with the file allowed: %v", err)
	}
}

// At project scope enable writes settings.json, so only adopt's own check
// covers the suppression in settings.local.json.
func TestAdoptProjectScopeRefusesLinkedLocalSettings(t *testing.T) {
	opts, repo, _ := fixture(t, "project")
	opts.Scope = bindings.ScopeProject
	moved := linkOutside(t, repo, ".claude/settings.local.json", "{}\n")

	_, err := Adopt(opts)
	refusedOutside(t, err)
	if got, _ := os.ReadFile(moved); string(got) != "{}\n" {
		t.Errorf("file outside the project changed: %s", got)
	}
	if _, err := os.Lstat(opts.LedgerPath); !os.IsNotExist(err) {
		t.Errorf("a ledger was written by a refused adopt (lstat: %v)", err)
	}
}

func TestAdoptChecksTheNamesItWritesUnder(t *testing.T) {
	opts, repo, _ := fixture(t, "project")
	agent := filepath.Join(opts.StoreRoot, "agents", "orchestrator", "planner.md")
	if err := os.MkdirAll(filepath.Dir(agent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent, []byte("---\nname: planner\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".claude", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(repo, ".claude", "agents", "vsdd-orchestrator")); err != nil {
		t.Fatal(err)
	}
	_, err := Adopt(opts)
	refusedOutside(t, err)
	if strings.Contains(err.Error(), "rolled back") {
		t.Errorf("refused only after writing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".claude", "settings.local.json")); !os.IsNotExist(err) {
		t.Errorf("suppression file exists after a refused adopt (lstat: %v)", err)
	}
}
