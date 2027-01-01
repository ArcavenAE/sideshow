package bindings

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packWith writes a pack holding the named files, each given relative to the
// pack's skills folder.
func packWith(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, ".claude", "skills", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func syncPack(t *testing.T, version, root string) {
	t.Helper()
	if _, _, err := runSync([]Binding{NewSkillDirBinding("demo", version, root)}); err != nil {
		t.Fatal(err)
	}
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("still there: %s (%v)", path, err)
	}
}

// A stale skill stays, and is named, when it is not what sync left there.
func TestSyncKeepsAStaleSkillTheUserChanged(t *testing.T) {
	two := map[string]string{"keep/SKILL.md": "k\n", "old/SKILL.md": "o\n"}
	one := map[string]string{"keep/SKILL.md": "k\n"}
	for name, change := range map[string]struct {
		file   string
		resync bool
	}{
		"edited":                       {file: "SKILL.md"},
		"a file added":                 {file: "mine.md"},
		"a file added before a resync": {file: "mine.md", resync: true},
		"edited before a resync that no longer writes that file": {file: "notes.md", resync: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newStaleEnv(t)
			// The first version ships one file more than the resync does.
			first := map[string]string{"old/notes.md": "n\n"}
			maps.Copy(first, two)
			syncPack(t, "1.0.0", packWith(t, first))
			own := filepath.Join(e.config, "skills", "old", change.file)
			if err := os.WriteFile(own, []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if change.resync {
				syncPack(t, "1.0.0", packWith(t, two))
			}
			out := captureStderr(t, func() { syncPack(t, "2.0.0", packWith(t, one)) })
			wantKept(t, own)
			if !strings.Contains(out, filepath.Join(e.config, "skills", "old")) {
				t.Errorf("the kept skill is not named: %q", out)
			}
		})
	}
}

// A skill nobody touched still goes, also after a version that dropped one of
// its files.
func TestSyncStillRemovesAnUnchangedStaleSkill(t *testing.T) {
	e := newStaleEnv(t)
	syncPack(t, "1.0.0", packWith(t, map[string]string{"old/SKILL.md": "o\n", "old/extra/a.md": "a\n"}))
	syncPack(t, "2.0.0", packWith(t, map[string]string{"old/SKILL.md": "o2\n"}))
	syncPack(t, "3.0.0", packWith(t, map[string]string{"new/SKILL.md": "n\n"}))
	wantGone(t, filepath.Join(e.config, "skills", "old"))
}

// A record from before digests were written cannot show anything.
func TestSyncKeepsAStaleEntryWithNoDigest(t *testing.T) {
	e := newStaleEnv(t)
	old := filepath.Join(e.config, "commands", "old.md")
	mustWrite(t, old)
	if err := saveManifest([]ManifestEntry{{Pack: "demo", Version: "1.0.0", Kind: "markdown-command", Path: old}}); err != nil {
		t.Fatal(err)
	}
	out := captureStderr(t, func() {
		if _, err := reconcile(nil); err != nil {
			t.Fatal(err)
		}
	})
	wantKept(t, old)
	if !strings.Contains(out, old) {
		t.Errorf("the kept command is not named: %q", out)
	}
}

// Protected state inside an entry keeps the entry, even one sync wrote whole.
func TestSyncKeepsAStaleSkillHoldingProtectedState(t *testing.T) {
	e := newStaleEnv(t)
	syncPack(t, "1.0.0", packWith(t, map[string]string{"old/SKILL.md": "o\n", "old/.factory/state": "s\n"}))
	syncPack(t, "2.0.0", packWith(t, map[string]string{"new/SKILL.md": "n\n"}))
	wantKept(t, filepath.Join(e.config, "skills", "old", ".factory", "state"))
}

// The removal happens in the folder that was checked.
func TestRemoveEntryRemovesWhatItChecked(t *testing.T) {
	config, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(first, "old", "SKILL.md"))
	mustWrite(t, filepath.Join(second, "old", "SKILL.md"))
	skills := filepath.Join(config, "skills")
	mustLink(t, first, skills)
	removed, err := removeEntry(filepath.Join(skills, "old"), func(string) bool {
		if err := os.Rename(skills, skills+".was"); err != nil {
			t.Fatal(err)
		}
		mustLink(t, second, skills)
		return true
	})
	if err != nil || !removed {
		t.Fatalf("removeEntry = %v, %v", removed, err)
	}
	wantKept(t, filepath.Join(second, "old", "SKILL.md"))
	wantGone(t, filepath.Join(first, "old"))
}

// A removal that fails is reported and stays recorded, and a later sync
// finishes it.
func TestReconcileKeepsTheRecordOfAFailedRemoval(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a folder with no write permission")
	}
	e := newStaleEnv(t)
	old := filepath.Join(e.config, "skills", "old")
	mustWrite(t, filepath.Join(old, "SKILL.md"))
	mustWrite(t, filepath.Join(old, "sub", "a.md"))
	digest, err := entryDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveManifest([]ManifestEntry{{Pack: "demo", Version: "1.0.0", Kind: "skill-dir", Path: old, Digest: digest}}); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(old, "sub")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	removed, err := reconcile(nil)
	if err == nil || len(removed) != 0 {
		t.Errorf("failed removal: removed = %v, err = %v; want none and an error", removed, err)
	}
	left, err := entryDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	wantRecorded(t, ManifestEntry{Pack: "demo", Version: "1.0.0", Kind: "skill-dir", Path: old, Digest: left})

	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	removed, err = reconcile(nil)
	if err != nil || len(removed) != 1 {
		t.Errorf("retry: removed = %v, err = %v; want the entry", removed, err)
	}
	wantGone(t, old)
	wantRecorded(t)
}
