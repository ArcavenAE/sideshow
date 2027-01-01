package pack

import (
	"os"
	"path/filepath"
	"testing"
)

// reviewStore points the store at a scratch folder that is unlocked on cleanup.
func reviewStore(t *testing.T, root string) {
	t.Helper()
	t.Setenv("SIDESHOW_HOME", root)
	t.Cleanup(func() { unlockAll(root) })
}

func unlockAll(root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}

func reviewWrite(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func reviewSource(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "demo")
	reviewWrite(t, filepath.Join(src, "pack.yaml"), "name: demo\nversion: 1.0.0\n", 0o644)
	reviewWrite(t, filepath.Join(src, "file.txt"), "from the source\n", 0o644)
	return src
}

func reviewLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func wantBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q (err %v), want %q", path, got, err, want)
	}
}

func TestInstallLeavesTheTargetOfALinkedMark(t *testing.T) {
	reviewStore(t, t.TempDir())
	keep := filepath.Join(t.TempDir(), "keep")
	reviewWrite(t, keep, "keep\n", 0o644)
	reviewLink(t, keep, filepath.Join(PacksDir(), "demo", ".installing-1.0.0"))
	if err := Install("demo", reviewSource(t), InstallOptions{}); err != nil {
		t.Errorf("install did not replace the linked mark: %v", err)
	}
	wantBytes(t, keep, "keep\n")
}

func TestForcedInstallRefusesALinkInsideTheVersion(t *testing.T) {
	reviewStore(t, t.TempDir())
	keep := filepath.Join(t.TempDir(), "keep")
	reviewWrite(t, keep, "keep\n", 0o644)
	reviewLink(t, keep, filepath.Join(PacksDir(), "demo", "1.0.0", "file.txt"))
	err := Install("demo", reviewSource(t), InstallOptions{Force: true})
	if err == nil {
		t.Errorf("install wrote over a version holding a link")
	}
	wantBytes(t, keep, "keep\n")
}

func TestStoreCheckRefusesAPathThatIsNotWhereItIsNamed(t *testing.T) {
	for name, build := range map[string]func(t *testing.T) string{
		"bound leads to packs": func(t *testing.T) string {
			reviewWrite(t, filepath.Join(PacksDir(), "demo", "1.0.0", "f"), "x", 0o644)
			reviewLink(t, PacksDir(), filepath.Join(SideshowDir(), "bound"))
			return filepath.Join(SideshowDir(), "bound", "demo", "1.0.0")
		},
		"parent leads out and the entry leads back": func(t *testing.T) string {
			in := filepath.Join(SideshowDir(), "in")
			reviewWrite(t, filepath.Join(in, "f"), "x", 0o644)
			out := t.TempDir()
			reviewLink(t, in, filepath.Join(out, "demo", "1.0.0"))
			reviewLink(t, out, filepath.Join(SideshowDir(), "bound"))
			return filepath.Join(SideshowDir(), "bound", "demo", "1.0.0")
		},
	} {
		t.Run(name, func(t *testing.T) {
			reviewStore(t, t.TempDir())
			if err := CheckInStore(build(t)); err == nil {
				t.Errorf("CheckInStore accepted it")
			}
		})
	}
}

func TestStoreCheckHonorsProtectionThroughALinkedRoot(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, ".factory", "store")
	reviewWrite(t, filepath.Join(real, "f"), "x", 0o644)
	link := filepath.Join(base, "store")
	reviewLink(t, real, link)
	reviewStore(t, link)
	if err := CheckInStore(filepath.Join(link, "bound", "demo", "1.0.0")); err == nil {
		t.Errorf("CheckInStore accepted a path inside protected state")
	}
}

func TestInstallKeepsTheMarkUntilItFinishes(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T){
		"current link": func(t *testing.T) {
			reviewWrite(t, filepath.Join(PacksDir(), "demo", "current", "f"), "x", 0o644)
		},
		"registry write": func(t *testing.T) {
			reviewLink(t, filepath.Join(SideshowDir(), "missing", "registry.yaml"), RegistryPath())
		},
	} {
		t.Run(name, func(t *testing.T) {
			reviewStore(t, t.TempDir())
			stop(t)
			if err := Install("demo", reviewSource(t), InstallOptions{Activate: true}); err == nil {
				t.Fatal("install succeeded, want a stop")
			}
			if unfinished, err := InstallUnfinished("demo", "1.0.0"); err != nil || !unfinished {
				t.Errorf("unfinished = %v (err %v), want the mark kept", unfinished, err)
			}
		})
	}
}

func TestSourceCheckReadsTheCensusAsInstallDoes(t *testing.T) {
	src := t.TempDir()
	reviewWrite(t, filepath.Join(src, "_bmad", "_config", "manifest.yaml"), "installation:\n  version: 6.0.0\nmodules: []\n", 0o644)
	reviewWrite(t, filepath.Join(src, ".claude", "skills", "x", "SKILL.md"), "x\n", 0o644)
	reviewWrite(t, filepath.Join(src, "_bmad", "bin", "tool"), "#!/bin/sh\n", 0o755)
	reviewWrite(t, filepath.Join(src, "exec-manifest.txt"), "bin/tool\n", 0o644)
	if err := CheckSource("bmad", src); err != nil {
		t.Errorf("CheckSource refused a source install accepts: %v", err)
	}
}

func TestInstallRefusesARegistryThatLeadsOutOfTheStore(t *testing.T) {
	reviewStore(t, t.TempDir())
	keep := filepath.Join(t.TempDir(), "registry.yaml")
	reviewWrite(t, keep, "packs: []\n", 0o644)
	reviewLink(t, keep, RegistryPath())
	if err := Install("demo", reviewSource(t), InstallOptions{}); err == nil {
		t.Errorf("install succeeded, want a refusal")
	}
	wantBytes(t, keep, "packs: []\n")
}
