package bindings

import (
	"os"
	"path/filepath"
	"testing"
)

// staleSkill records one skill as synced before and returns its folder.
func staleSkill(t *testing.T) (skills, old string) {
	t.Helper()
	e := newStaleEnv(t)
	skills = filepath.Join(e.config, "skills")
	old = filepath.Join(skills, "old")
	mustWrite(t, filepath.Join(old, "SKILL.md"))
	digest, err := entryDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveManifest([]ManifestEntry{{Pack: "demo", Version: "1.0.0", Kind: "skill-dir", Path: old, Digest: digest}}); err != nil {
		t.Fatal(err)
	}
	return skills, old
}

// failOnce runs a reconcile while the skills folder cannot be opened.
func failOnce(t *testing.T, skills string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root opens any folder")
	}
	if err := os.Chmod(skills, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(skills, 0o755) })
	captureStderr(t, func() {
		if _, err := reconcile(nil); err == nil {
			t.Error("reconcile reported no failure")
		}
	})
	if err := os.Chmod(skills, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileRetryKeepsAnEditedEntry(t *testing.T) {
	skills, old := staleSkill(t)
	edited := filepath.Join(old, "SKILL.md")
	if err := os.WriteFile(edited, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failOnce(t, skills)
	captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Error(err)
		}
	})
	wantKept(t, edited)
}

func TestReconcileMarksTheRecordIncompleteUntilTheRetry(t *testing.T) {
	skills, _ := staleSkill(t)
	failOnce(t, skills)
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if m.IsComplete() {
		t.Error("the record reads complete after a failed removal")
	}
	if len(m.Failed) != 1 || m.Failed[0].Pack != "demo" || m.Failed[0].Version != "1.0.0" ||
		m.Failed[0].Kind != "skill-dir" || m.Failed[0].Error == "" {
		t.Errorf("failed = %+v, want the one entry and its error", m.Failed)
	}
	if _, err := reconcile(nil); err != nil {
		t.Fatal(err)
	}
	m, err = loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsComplete() || len(m.Failed) != 0 {
		t.Errorf("complete = %v, failed = %+v after a good retry", m.IsComplete(), m.Failed)
	}
}

func TestRemoveEntryRemovesOnlyWhatItAccepted(t *testing.T) {
	_, old := staleSkill(t)
	later := filepath.Join(old, "later")
	gone, err := removeEntry(old, func(string) bool {
		mustWrite(t, later)
		return true
	})
	if err != nil || !gone {
		t.Fatalf("removeEntry = %v, %v", gone, err)
	}
	wantKept(t, later)
}

func TestRemoveEntryPutsBackAnEntryRefusedAfterTheMove(t *testing.T) {
	skills, old := staleSkill(t)
	calls := 0
	gone, err := removeEntry(old, func(string) bool {
		calls++
		return calls == 1
	})
	if err != nil || gone {
		t.Fatalf("removeEntry = %v, %v", gone, err)
	}
	wantKept(t, filepath.Join(old, "SKILL.md"))
	if names, err := os.ReadDir(skills); err != nil || len(names) != 1 {
		t.Errorf("skills folder holds %v, %v", names, err)
	}
}
