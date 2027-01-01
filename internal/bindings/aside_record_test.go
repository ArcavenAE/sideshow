package bindings

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

const earlierAside = ".sideshow-removing-0011223344556677"

// atAside records demo's skill "old" at a temporary name, as a removal that
// did not finish leaves it.
func atAside(t *testing.T) (skills string, rec ManifestEntry) {
	t.Helper()
	e := newStaleEnv(t)
	skills = filepath.Join(e.config, "skills")
	aside := filepath.Join(skills, earlierAside)
	mustWrite(t, filepath.Join(aside, "SKILL.md"))
	mustWrite(t, filepath.Join(aside, "sub", "f"))
	digest, err := entryDigest(aside)
	if err != nil {
		t.Fatal(err)
	}
	rec = ManifestEntry{Pack: "demo", Version: "1.0.0", Kind: "skill-dir", Path: aside, Was: "old", Digest: digest}
	if err := saveManifest([]ManifestEntry{rec}); err != nil {
		t.Fatal(err)
	}
	return skills, rec
}

func TestUninstallFailedRemovalKeepsTheRecordAtTheTemporaryName(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from any folder")
	}
	_, rec := atAside(t)
	rendered := t.TempDir()
	mustWrite(t, filepath.Join(rendered, "skills", "old", "SKILL.md"))
	mustWrite(t, filepath.Join(rendered, "skills", "old", "sub", "f"))
	sub := filepath.Join(rec.Path, "sub")
	if err := os.Chmod(sub, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })

	r := &PackRemoval{Remove: []ManifestEntry{rec}, name: "demo", all: true, rendered: map[string]string{"1.0.0": rendered}}
	if _, err := r.Apply(); err == nil {
		t.Fatal("Apply reported no failure")
	}
	wantKept(t, filepath.Join(sub, "f"))
	wantRecorded(t, rec)
}

func TestRemovalStoppedAfterTheRecordLosesNoEntryAtATemporaryName(t *testing.T) {
	_, rec := atAside(t)
	func() {
		defer func() { _ = recover() }()
		_, err := removeEntry(rec.Path, func(string) bool { return true }, func(next string) error {
			if err := saveManifest([]ManifestEntry{rec.movedTo(next)}); err != nil {
				t.Fatal(err)
			}
			panic("stopped after the record, before the move")
		})
		if err != nil {
			t.Error(err)
		}
	}()

	if _, err := os.Lstat(rec.Path); errors.Is(err, fs.ErrNotExist) {
		return // removed
	}
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != 1 || m.Entries[0].settle().Path != rec.Path {
		t.Errorf("entry left at %s, recorded = %+v", rec.Path, m.Entries)
	}
}

func TestRerecordFailsWhenItReplacesNothing(t *testing.T) {
	skills, rec := atAside(t)
	if err := rerecord(filepath.Join(skills, "absent"), rec); err == nil {
		t.Error("rerecord replaced nothing and reported no error")
	}
}

func TestLoadManifestRefusesAWasThatIsNotOneName(t *testing.T) {
	for _, was := range []string{".", "..", "../old", "a/b", "/old"} {
		t.Run(was, func(t *testing.T) {
			_, rec := atAside(t)
			rec.Was = was
			if err := saveManifest([]ManifestEntry{rec}); err != nil {
				t.Fatal(err)
			}
			if _, err := loadManifest(); err == nil {
				t.Errorf("loadManifest accepted was %q", was)
			}
		})
	}
}

func TestPlanPackRemovalChecksTheSettledPath(t *testing.T) {
	skills, rec := atAside(t)
	rec.Path, rec.Was = filepath.Join(skills, ".sideshow-removing-absent"), ".git"
	if err := saveManifest([]ManifestEntry{rec}); err != nil {
		t.Fatal(err)
	}
	r, err := PlanPackRemoval("demo", []string{"1.0.0"}, true)
	if err == nil {
		r.Close()
		t.Error("the plan accepted a record that settles into protected state")
	}
}

func TestPlanPackRemovalSettlesAnotherPacksRecord(t *testing.T) {
	skills, rec := atAside(t)
	old := filepath.Join(skills, "old")
	mustWrite(t, filepath.Join(old, "SKILL.md"))
	mine := rec
	mine.Path, mine.Was = old, ""
	theirs := rec
	theirs.Pack, theirs.Path = "other", filepath.Join(skills, ".sideshow-removing-absent")
	if err := saveManifest([]ManifestEntry{theirs, mine}); err != nil {
		t.Fatal(err)
	}
	r, err := PlanPackRemoval("demo", []string{"1.0.0"}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if len(r.Keep) != 1 || r.Keep[0].Reason != "another pack also records it" {
		t.Errorf("keep = %+v, remove = %+v, want the entry kept for the other pack", r.Keep, r.Remove)
	}
}

// A removal that stops part-way and cannot give the entry its name back
// records what is left, so the next sync removes it.
func TestReconcileRecordsWhatIsLeftWhenAStoppedRemovalCannotGoBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from any folder")
	}
	_, old := staleSkill(t)
	mustWrite(t, filepath.Join(old, "sub", "f"))
	digest, err := entryDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveManifest([]ManifestEntry{{Pack: "demo", Version: "1.0.0", Kind: "skill-dir", Path: old, Digest: digest}}); err != nil {
		t.Fatal(err)
	}
	var aside string
	onMove(t, func(at string) {
		aside = at
		mustWrite(t, filepath.Join(old, "newer"))
		if err := os.Chmod(filepath.Join(at, "sub"), 0o500); err != nil {
			t.Fatal(err)
		}
	})
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(aside, "sub"), 0o755) })
	captureStderr(t, func() {
		if _, err := reconcile(nil); err == nil {
			t.Error("reconcile reported no failure")
		}
	})

	left, err := entryDigest(aside)
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != 1 || m.Entries[0].Digest != left {
		t.Errorf("recorded = %+v, want the digest of what is left, %s", m.Entries, left)
	}
}

// The record written before a move names each path once.
func TestReconcileRecordBeforeTheMoveNamesAPathOnce(t *testing.T) {
	skills, old := staleSkill(t)
	m, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	keep := m.Entries[0]
	keep.Path = filepath.Join(skills, "keep")
	mustWrite(t, filepath.Join(keep.Path, "SKILL.md"))
	if err := saveManifest([]ManifestEntry{m.Entries[0], keep}); err != nil {
		t.Fatal(err)
	}
	var during []ManifestEntry
	onMove(t, func(string) {
		now, err := loadManifest()
		if err != nil {
			t.Fatal(err)
		}
		during = now.Entries
	})
	if _, err := reconcile([]ManifestEntry{keep}); err != nil {
		t.Fatal(err)
	}
	wantGone(t, old)
	n := 0
	for _, e := range during {
		if e.Path == keep.Path {
			n++
		}
	}
	if n != 1 {
		t.Errorf("records of %s before the move = %d, want 1: %+v", keep.Path, n, during)
	}
}
