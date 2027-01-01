package bindings

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/preserve"
)

// onMove runs fn once an entry is at its temporary name, for this test only.
func onMove(t *testing.T, fn func(aside string)) {
	t.Helper()
	old := afterMove
	afterMove = fn
	t.Cleanup(func() { afterMove = old })
}

// blockReturn takes the old name again and puts protected state in the moved
// entry, so that it is refused and cannot go back. It returns the new file.
func blockReturn(t *testing.T, old string, aside *string) string {
	t.Helper()
	newer := filepath.Join(old, "newer")
	onMove(t, func(at string) {
		*aside = at
		mustWrite(t, filepath.Join(at, ".git", "HEAD"))
		mustWrite(t, newer)
	})
	return newer
}

// clearProtected takes the protected state out of the moved entry again.
func clearProtected(t *testing.T, aside string) {
	t.Helper()
	onMove(t, func(string) {})
	if err := os.Rename(filepath.Join(aside, ".git"), filepath.Join(t.TempDir(), "git")); err != nil {
		t.Fatal(err)
	}
}

// wantAt wants the one record to name the entry's temporary place.
func wantAt(t *testing.T, aside string) *SyncManifest {
	t.Helper()
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != 1 || filepath.Base(m.Entries[0].Path) != filepath.Base(aside) || m.Entries[0].Was != "old" {
		t.Errorf("recorded = %+v, want the entry at %s, was old", m.Entries, filepath.Base(aside))
	}
	return m
}

func TestReconcileRecordsAnEntryThatCouldNotGoBack(t *testing.T) {
	_, old := staleSkill(t)
	var aside string
	newer := blockReturn(t, old, &aside)
	var err error
	captureStderr(t, func() { _, err = reconcile(nil) })
	if err == nil {
		t.Error("reconcile reported no failure")
	}
	if m := wantAt(t, aside); m.IsComplete() {
		t.Error("the record reads complete")
	}

	clearProtected(t, aside)
	captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Error(err)
		}
	})
	wantGone(t, aside)
	wantKept(t, newer)
	wantRecorded(t)
}

func TestReconcileFindsAnEntryAfterAnInterruptedRemoval(t *testing.T) {
	staleSkill(t)
	var aside string
	onMove(t, func(at string) {
		aside = at
		panic("interrupted")
	})
	func() {
		defer func() { _ = recover() }()
		_, _ = reconcile(nil)
	}()
	wantAt(t, aside)

	onMove(t, func(string) {})
	captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Error(err)
		}
	})
	wantGone(t, aside)
	wantRecorded(t)
}

// A run can stop between recording the temporary name and using it.
func TestReconcileUsesTheOwnNameWhenTheTemporaryOneIsUnused(t *testing.T) {
	skills, old := staleSkill(t)
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	e := m.Entries[0]
	e.Path, e.Was = filepath.Join(skills, ".sideshow-removing-0"), "old"
	if err := saveManifest([]ManifestEntry{e}); err != nil {
		t.Fatal(err)
	}
	captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Error(err)
		}
	})
	wantGone(t, old)
	wantRecorded(t)
}

func TestPackRemovalRecordsAnEntryThatCouldNotGoBack(t *testing.T) {
	_, old := staleSkill(t)
	rendered := t.TempDir()
	mustWrite(t, filepath.Join(rendered, "skills", "old", "SKILL.md"))
	removal := func() *PackRemoval {
		t.Helper()
		m, err := loadManifest()
		if err != nil {
			t.Fatal(err)
		}
		return &PackRemoval{Remove: m.Entries, name: "demo", all: true, rendered: map[string]string{"1.0.0": rendered}}
	}
	var aside string
	newer := blockReturn(t, old, &aside)
	if _, err := removal().Apply(); err == nil {
		t.Error("Apply reported no failure")
	}
	wantAt(t, aside)

	clearProtected(t, aside)
	kept, err := removal().Apply()
	if err != nil || len(kept) != 0 {
		t.Errorf("retry: kept = %v, err = %v", kept, err)
	}
	wantGone(t, aside)
	wantKept(t, newer)
	wantRecorded(t)
}

func TestReconcileGivesTheReadErrorForAnUnreadableEntry(t *testing.T) {
	_, old := staleSkill(t)
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	file := filepath.Join(old, "SKILL.md")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(file, 0o644) })
	out := captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "permission denied") {
		t.Errorf("the warning does not give the read error: %q", out)
	}
	wantKept(t, file)
}

func TestSyncPrintsTheCountWhenAStaleRemovalFails(t *testing.T) {
	skills, _ := staleSkill(t)
	if os.Geteuid() == 0 {
		t.Skip("root opens any folder")
	}
	write := "packs:\n  - name: demo\n    version: 1.1.0\n    path: " + t.TempDir() + "\n"
	if err := os.WriteFile(pack.RegistryPath(), []byte(write), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(skills, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(skills, 0o755) })
	t.Chdir(t.TempDir())

	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var syncErr error
	captureStderr(t, func() { syncErr = SyncLocked() })
	os.Stdout = stdout
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if syncErr == nil || !strings.Contains(string(out), "Synced 0 artifacts") {
		t.Errorf("err = %v, output %q", syncErr, out)
	}
}

// A failed return is the error, also when the entry is protected.
func TestRemoveEntryReportsAFailedReturnAheadOfProtectedState(t *testing.T) {
	_, old := staleSkill(t)
	var aside string
	blockReturn(t, old, &aside)
	gone, err := removeEntry(old, func(string) bool { return true })
	if gone || err == nil {
		t.Fatalf("removeEntry = %v, %v", gone, err)
	}
	var protected *preserve.ErrProtected
	if errors.As(err, &protected) {
		t.Errorf("reads as a protected entry that stayed: %v", err)
	}
}
