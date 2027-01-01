package main

import (
	"os"
	"path/filepath"
	"testing"
)

// librarySource writes a library that ships one skill.
func librarySource(t *testing.T, version string) string {
	t.Helper()
	src := t.TempDir()
	writeSetupFile(t, filepath.Join(src, "company.toml"), "name = \"lib\"\nversion = \""+version+"\"\nsource = \"x\"\n", 0o644)
	writeSetupFile(t, filepath.Join(src, ".claude", "skills", "lib-hello", "SKILL.md"), "---\nname: lib-hello\n---\n\nbody\n", 0o644)
	return src
}

// A stopped run leaves one version with no folder while another is synced.
func TestUninstallGoesOnWhenAVersionFolderIsGone(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"demo", "lib"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			for _, v := range []string{"1.0.0", "1.1.0"} {
				if name == "lib" {
					e.mustRun(t, "install", name, "--from", librarySource(t, v), "--no-permissions")
				} else {
					e.installSkillPack(t, name, v)
				}
			}
			e.mustRun(t, "commands", "sync")
			wantPresent(t, e.skill(name+"-hello"))
			dir := e.versionDir(name, "1.0.0")
			if name == "lib" {
				dir = e.versionDir(name, "1.1.0")
				e.mustRun(t, "use", name, "1.0.0")
			}
			writable(t, dir)
			moved := filepath.Join(t.TempDir(), "gone")
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			// A store folder is read-only; unlock it so cleanup works.
			t.Cleanup(func() {
				_ = filepath.WalkDir(moved, func(p string, d os.DirEntry, err error) error {
					if err == nil && d.IsDir() {
						_ = os.Chmod(p, 0o755)
					}
					return nil
				})
			})
			writeSetupFile(t, filepath.Join(e.data, "packs", name, ".installing-"+filepath.Base(dir)), "", 0o644)
			out, code := e.run(t, "uninstall", name, "--yes")
			wantExit(t, code, out, true)
			wantGone(t, e.versionDir(name, "1.0.0"), e.versionDir(name, "1.1.0"))
			// The skill was synced from the version that still has its folder.
			wantGone(t, e.skill(name+"-hello"))
		})
	}
}

// damageListThenFollowTheAdvice refuses on a damaged list, then does what the
// message says.
func (e setupEnv) damageListThenFollowTheAdvice(t *testing.T, list, pack string) {
	t.Helper()
	writeSetupFile(t, list, "\x00{{{", 0o644)
	out, code := e.run(t, "uninstall", pack, "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "move it aside, then run the same command again")
	moveAway(t, list)
	e.mustRun(t, "uninstall", pack, "--yes")
}

func TestUninstallAdviceForADamagedListWorksForALibrary(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRun(t, "install", "lib", "--from", librarySource(t, "1.0.0"), "--no-permissions")
	e.damageListThenFollowTheAdvice(t, filepath.Join(e.data, "filelists", "packs", "lib", "1.0.0"), "lib")
	wantGone(t, e.versionDir("lib", "1.0.0"))
}

func TestUninstallAdviceForADamagedListWorksForARenderedCopy(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRun(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRun(t, "enable", "vsdd-factory")
	e.mustRun(t, "disable", "vsdd-factory")
	e.damageListThenFollowTheAdvice(t, filepath.Join(e.data, "filelists", "bound", "vsdd-factory", rc1), "vsdd-factory")
	wantGone(t, e.versionDir("vsdd-factory", rc1))
	if _, err := os.Lstat(filepath.Join(e.data, "bound", "vsdd-factory", rc1)); err != nil {
		t.Errorf("the rendered copy with no list should stay: %v", err)
	}
}
