package bindings

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// staleEnv is a scratch store and config dir for one stale removal.
type staleEnv struct{ config, outside string }

func newStaleEnv(t *testing.T) staleEnv {
	t.Helper()
	e := staleEnv{config: t.TempDir(), outside: t.TempDir()}
	t.Setenv("SIDESHOW_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", e.config)
	return e
}

func mustWrite(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// reconcileStale records path as synced before, then reconciles a sync that
// no longer writes it.
func reconcileStale(t *testing.T, kind, path string, removals int) {
	t.Helper()
	if err := saveManifest([]ManifestEntry{{Pack: "demo", Version: "1.0.0", Kind: kind, Path: path}}); err != nil {
		t.Fatal(err)
	}
	removed, err := reconcile(nil)
	if err != nil {
		t.Fatal(err)
	}
	// This is the list sync prints as removed.
	if len(removed) != removals {
		t.Errorf("reported %d removal(s), want %d: %v", len(removed), removals, removed)
	}
}

func wantKept(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("removed, but should have stayed: %s (%v)", path, err)
	}
}

func TestReconcileRemovesOnlyAnEntryDirectlyInATargetFolder(t *testing.T) {
	sep := string(filepath.Separator)
	for name, build := range map[string]func(t *testing.T, e staleEnv) (recorded, survivor string){
		"through a link": func(t *testing.T, e staleEnv) (string, string) {
			mustWrite(t, filepath.Join(e.outside, "victim", "file"))
			mustLink(t, e.outside, filepath.Join(e.config, "skills", "link"))
			return filepath.Join(e.config, "skills", "link", "victim"), filepath.Join(e.outside, "victim", "file")
		},
		"dot dot after a link": func(t *testing.T, e staleEnv) (string, string) {
			mustWrite(t, filepath.Join(e.outside, "victim", "file"))
			if err := os.MkdirAll(filepath.Join(e.outside, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			mustLink(t, filepath.Join(e.outside, "sub"), filepath.Join(e.config, "skills", "link"))
			// Joined by hand: filepath.Join would clean the text.
			return filepath.Join(e.config, "skills", "link") + sep + ".." + sep + "victim", filepath.Join(e.outside, "victim", "file")
		},
		"below a folder in skills": func(t *testing.T, e staleEnv) (string, string) {
			inner := filepath.Join(e.config, "skills", "shared", "inner")
			mustWrite(t, filepath.Join(inner, "SKILL.md"))
			return inner, filepath.Join(inner, "SKILL.md")
		},
		"through a link in commands": func(t *testing.T, e staleEnv) (string, string) {
			mustWrite(t, filepath.Join(e.outside, "victim.md"))
			mustLink(t, e.outside, filepath.Join(e.config, "commands", "link"))
			return filepath.Join(e.config, "commands", "link", "victim.md"), filepath.Join(e.outside, "victim.md")
		},
		"skills folder linked into protected state": func(t *testing.T, e staleEnv) (string, string) {
			protected := filepath.Join(e.outside, ".factory", "skills")
			mustWrite(t, filepath.Join(protected, "old", "SKILL.md"))
			mustLink(t, protected, filepath.Join(e.config, "skills"))
			return filepath.Join(e.config, "skills", "old"), filepath.Join(protected, "old", "SKILL.md")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newStaleEnv(t)
			recorded, survivor := build(t, e)
			kind := "skill-dir"
			if filepath.Ext(recorded) == ".md" {
				kind = "markdown-command"
			}
			reconcileStale(t, kind, recorded, 0)
			wantKept(t, survivor)
		})
	}
}

// The ordinary removal, also through a skills folder that is a link.
func TestReconcileStillRemovesAStaleEntry(t *testing.T) {
	for name, linked := range map[string]bool{"plain folder": false, "linked folder": true} {
		t.Run(name, func(t *testing.T) {
			e := newStaleEnv(t)
			if linked {
				mustLink(t, e.outside, filepath.Join(e.config, "skills"))
			}
			old := filepath.Join(e.config, "skills", "old")
			mustWrite(t, filepath.Join(old, "SKILL.md"))
			reconcileStale(t, "skill-dir", old, 1)
			if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("stale entry still there: %s (%v)", old, err)
			}
		})
	}
}

func TestReconcileStillRemovesAStaleCommand(t *testing.T) {
	e := newStaleEnv(t)
	old := filepath.Join(e.config, "commands", "old.md")
	mustWrite(t, old)
	reconcileStale(t, "markdown-command", old, 1)
	if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale command still there: %s (%v)", old, err)
	}
}

// With a relative config dir the recorded paths are relative, and the warning
// has to say that this is why they stay.
func TestReconcileSaysARelativePathIsNotCleanAndAbsolute(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("SIDESHOW_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "cfg")
	old := filepath.Join("cfg", "skills", "old")
	mustWrite(t, filepath.Join(old, "SKILL.md"))
	out := captureStderr(t, func() { reconcileStale(t, "skill-dir", old, 0) })
	wantKept(t, old)
	if !strings.Contains(out, "it is not a clean absolute path directly in ") {
		t.Errorf("the warning does not give the reason: %q", out)
	}
}

// A recorded path that cannot be examined is reported, not passed over.
func TestReconcileWarnsAboutAPathItCannotExamine(t *testing.T) {
	e := newStaleEnv(t)
	long := filepath.Join(e.config, "skills", strings.Repeat("a", 5000))
	out := captureStderr(t, func() { reconcileStale(t, "skill-dir", long, 0) })
	if !strings.Contains(out, long) {
		t.Errorf("nothing was said about the path: %q", out)
	}
}

// An entry that is already gone is passed over without a word.
func TestReconcileSaysNothingAboutAPathAlreadyGone(t *testing.T) {
	e := newStaleEnv(t)
	gone := filepath.Join(e.config, "skills", "gone")
	if out := captureStderr(t, func() { reconcileStale(t, "skill-dir", gone, 0) }); out != "" {
		t.Errorf("warned about a path that is already gone: %q", out)
	}
}
