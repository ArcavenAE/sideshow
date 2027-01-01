package main

import (
	"os"
	"path/filepath"
	"testing"
)

func (e setupEnv) fileList(version string) string {
	return filepath.Join(e.data, "filelists", "packs", "demo", version)
}

// A folder of lists that takes no change stops a run after the registry entry.
func TestUninstallFinishesAfterAStopBetweenTheListsAndTheMark(t *testing.T) {
	t.Parallel()
	for name, arg := range map[string]string{"whole pack": "demo", "one version": "demo@1.0.0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			if name == "one version" {
				e.installSkillPack(t, "demo", "1.1.0")
			}
			lists := filepath.Dir(e.fileList("1.0.0"))
			if err := os.Chmod(lists, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(lists, 0o755) })
			out, code := e.run(t, "uninstall", arg, "--yes")
			wantExit(t, code, out, false)
			mark := filepath.Join(e.data, "packs", "demo", ".installing-1.0.0")
			wantPresent(t, mark)
			if err := os.Chmod(lists, 0o755); err != nil {
				t.Fatal(err)
			}
			out, code = e.run(t, "uninstall", arg, "--yes")
			wantExit(t, code, out, true)
			wantGone(t, mark, e.fileList("1.0.0"))
		})
	}
}

// linkOut moves path outside the store and leaves a link in its place.
func linkOut(t *testing.T, path string) (moved string) {
	t.Helper()
	moved = filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, path); err != nil {
		t.Fatal(err)
	}
	return moved
}

func TestUninstallRefusesALinkedFileList(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]func(e setupEnv) string{
		"the list":   func(e setupEnv) string { return e.fileList("1.0.0") },
		"its folder": func(e setupEnv) string { return filepath.Dir(e.fileList("1.0.0")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := syncedDemo(t)
			moved := linkOut(t, link(e))
			out, code := e.run(t, "uninstall", "demo", "--yes")
			wantExit(t, code, out, false)
			wantText(t, out, "filelists")
			wantPresent(t, moved, e.skill("demo-hello"), e.versionDir("demo", "1.0.0"))
		})
	}
}

func TestInstallWritesNoFileListThroughALink(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	src := skillSource(t, "demo", "1.0.0")
	e.mustRun(t, "install", "demo", "--from", src, "--no-permissions")
	// The list stays sound, so only the link is wrong with it.
	moved := linkOut(t, e.fileList("1.0.0"))
	sound, err := os.ReadFile(moved)
	if err != nil {
		t.Fatal(err)
	}
	// A new source file, so that a write through the link would change the list.
	writeSetupFile(t, filepath.Join(src, "extra.md"), "new\n", 0o644)
	out, code := e.run(t, "install", "demo", "--from", src, "--no-permissions", "--force")
	wantExit(t, code, out, false)
	if data, err := os.ReadFile(moved); err != nil || string(data) != string(sound) {
		t.Errorf("install wrote outside the store: %q %v", data, err)
	}
}

func TestEnableWritesNoFileListThroughALink(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRun(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRun(t, "enable", "vsdd-factory")
	e.mustRun(t, "disable", "vsdd-factory")
	list := filepath.Join(e.data, "filelists", "bound", "vsdd-factory", rc1)
	moved := linkOut(t, list)
	writeSetupFile(t, moved, "{}\n", 0o644)
	out, code := e.run(t, "enable", "vsdd-factory")
	wantExit(t, code, out, false)
	if data, err := os.ReadFile(moved); err != nil || string(data) != "{}\n" {
		t.Errorf("enable wrote outside the store: %q %v", data, err)
	}
}

// A sound list that belongs to another tree claims nothing here.
func TestUninstallRefusesAFileListOfAnotherVersion(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.installSkillPack(t, "demo", "1.1.0")
	other, err := os.ReadFile(e.fileList("1.1.0"))
	if err != nil {
		t.Fatal(err)
	}
	writeSetupFile(t, e.fileList("1.0.0"), string(other), 0o644)
	out, code := e.run(t, "uninstall", "demo@1.0.0", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "does not belong", "run the same command again")
	// A file the two versions share: the folder alone would stay either way.
	wantPresent(t, filepath.Join(e.versionDir("demo", "1.0.0"), ".claude", "skills", "demo-hello", "SKILL.md"))
}
