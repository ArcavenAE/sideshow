package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moveAway takes path out of the store, if it is there, without removing it.
func moveAway(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, filepath.Join(t.TempDir(), filepath.Base(path))); err != nil && exists(path) {
		t.Fatal(err)
	}
}

// writable unlocks a frozen store folder for a test to change.
func writable(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// A registry lock that cannot be opened stops a run after the folder is gone.
func TestUninstallFinishesAfterAStopPastTheVersionFolder(t *testing.T) {
	t.Parallel()
	for name, arg := range map[string]string{"whole pack": "demo", "one version": "demo@1.0.0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			if name == "one version" {
				e.installSkillPack(t, "demo", "1.1.0")
			}
			lock := filepath.Join(e.data, ".registry.lock")
			moveAway(t, lock)
			if err := os.Symlink(filepath.Join(t.TempDir(), "absent", "lock"), lock); err != nil {
				t.Fatal(err)
			}
			out, code := e.run(t, "uninstall", arg, "--yes")
			wantExit(t, code, out, false)
			mark := filepath.Join(e.data, "packs", "demo", ".installing-1.0.0")
			wantGone(t, e.versionDir("demo", "1.0.0"))
			wantPresent(t, mark)
			moveAway(t, lock)
			out, code = e.run(t, "uninstall", arg, "--yes")
			wantExit(t, code, out, true)
			wantGone(t, mark)
		})
	}
}

// The state a stop inside the folder leaves: the mark, and part of the folder.
func TestUninstallFinishesAVersionLeftPartWay(t *testing.T) {
	t.Parallel()
	for name, arg := range map[string]string{"whole pack": "demo", "one version": "demo@1.0.0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			e.installSkillPack(t, "demo", "1.1.0")
			dir := e.versionDir("demo", "1.0.0")
			writable(t, dir)
			moveAway(t, filepath.Join(dir, "pack.yaml"))
			writeSetupFile(t, filepath.Join(e.data, "packs", "demo", ".installing-1.0.0"), "", 0o644)
			out, code := e.run(t, "uninstall", arg, "--yes")
			wantExit(t, code, out, true)
			wantGone(t, dir)
		})
	}
}

func TestUninstallClaimsNoRecordChangeWhenItFails(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	writeSetupFile(t, filepath.Join(e.skill("demo-hello"), "SKILL.md"), "my edit\n", 0o644)
	// The manifest cannot be replaced in a folder that takes no new file.
	if err := os.Chmod(e.data, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(e.data, 0o755) })
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "write sync manifest")
	if strings.Contains(out, "no longer records") {
		t.Errorf("a failed run says a record was dropped:\n%s", out)
	}
}

// addToVersion puts a user's file in an installed version and edits another.
func (e setupEnv) addToVersion(t *testing.T, name, version string) (added, edited string) {
	t.Helper()
	dir := e.versionDir(name, version)
	writable(t, dir)
	added = filepath.Join(dir, "notes.md")
	writeSetupFile(t, added, "mine\n", 0o644)
	edited = filepath.Join(dir, "pack.yaml")
	writable(t, edited)
	writeSetupFile(t, edited, "name: "+name+"\nversion: "+version+"\n# mine\n", 0o644)
	return added, edited
}

func TestUninstallKeepsWhatWasAddedInsideAVersion(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	added, edited := e.addToVersion(t, "demo", "1.0.0")
	out := e.mustRun(t, "uninstall", "demo", "--yes")
	wantText(t, out, added, edited)
	wantPresent(t, added, edited)
	wantGone(t, filepath.Join(e.versionDir("demo", "1.0.0"), ".claude", "skills", "demo-hello", "SKILL.md"))
}

func TestUninstallKeepsWhatWasAddedInsideARenderedCopy(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRun(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRun(t, "enable", "vsdd-factory")
	e.mustRun(t, "disable", "vsdd-factory")
	added := filepath.Join(e.data, "bound", "vsdd-factory", rc1, "notes.md")
	writeSetupFile(t, added, "mine\n", 0o644)
	out := e.mustRun(t, "uninstall", "vsdd-factory", "--yes")
	wantText(t, out, added)
	wantPresent(t, added)
	wantGone(t, e.versionDir("vsdd-factory", rc1))
}

// A version installed by an older sideshow has no list of its files.
func TestUninstallRefusesAVersionWithNoFileList(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	moveAway(t, filepath.Join(e.data, "filelists", "packs", "demo", "1.0.0"))
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "--force", "writes over")
	wantPresent(t, e.versionDir("demo", "1.0.0"), e.skill("demo-hello"))
}

// install --force writes over the source's files and leaves every other one,
// and the list it writes does not claim those.
func TestUninstallAfterAForcedInstallKeepsAnAddedFile(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	src := skillSource(t, "demo", "1.0.0")
	e.mustRun(t, "install", "demo", "--from", src, "--no-permissions")
	added, edited := e.addToVersion(t, "demo", "1.0.0")
	moveAway(t, filepath.Join(e.data, "filelists", "packs", "demo", "1.0.0"))
	e.mustRun(t, "install", "demo", "--from", src, "--no-permissions", "--force")
	wantPresent(t, added)
	if data, err := os.ReadFile(edited); err != nil || strings.Contains(string(data), "# mine") {
		t.Errorf("install --force left the edit in a source file: %q %v", data, err)
	}
	e.mustRun(t, "uninstall", "demo", "--yes")
	wantPresent(t, added)
	wantGone(t, edited)
}

// A library installed before file lists has its recorded tree hash.
func TestUninstallRemovesALibraryThatMatchesItsTreeHash(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	src := t.TempDir()
	writeSetupFile(t, filepath.Join(src, "company.toml"), "name = \"lib\"\nversion = \"1.0.0\"\nsource = \"x\"\n", 0o644)
	e.mustRun(t, "install", "lib", "--from", src, "--no-permissions")
	moveAway(t, filepath.Join(e.data, "filelists", "packs", "lib", "1.0.0"))
	e.mustRun(t, "uninstall", "lib", "--yes")
	wantGone(t, e.versionDir("lib", "1.0.0"))
}

func TestUninstallRefusesASkillsFolderThatLeadsIntoProtectedState(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	moved := filepath.Join(t.TempDir(), ".factory", "skills")
	for _, d := range []string{moved, filepath.Join(e.home, ".claude")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(moved, filepath.Join(e.home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	e.mustRun(t, "commands", "sync")
	e.refusedUninstall(t, "demo", "protected")
}

func TestUninstallRefusesALedgerRowThatDoesNotMatchItsStorePath(t *testing.T) {
	t.Parallel()
	for name, version := range map[string]string{"malformed version": "1.0.0/", "another version": "9.9.9"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			e.installSkillPack(t, "demo", "1.1.0")
			writeSetupFile(t, filepath.Join(e.data, "repo-bindings.yaml"),
				"repos:\n  "+e.repo+":\n    demo:\n      version: "+version+"\n      channel: sideshow-native\n      store_path: "+e.versionDir("demo", "1.0.0")+"\n", 0o644)
			out, code := e.run(t, "uninstall", "demo@1.0.0", "--yes")
			wantExit(t, code, out, false)
			wantText(t, out, "repo-bindings.yaml")
			wantPresent(t, e.versionDir("demo", "1.0.0"))
		})
	}
}
