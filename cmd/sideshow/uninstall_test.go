package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests drive the built binary in a scratch home, as setup_test.go does.

// skillSource writes an unsigned pack whose skill binds at user scope.
func skillSource(t *testing.T, name, version string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), name+"-"+version)
	writeSetupFile(t, filepath.Join(src, "pack.yaml"), "name: "+name+"\nversion: "+version+"\n", 0o644)
	writeSetupFile(t, filepath.Join(src, ".claude", "skills", name+"-hello", "SKILL.md"),
		"---\nname: "+name+"-hello\n---\n\nbody\n", 0o644)
	return src
}

func (e setupEnv) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, code := e.run(t, args...)
	if code != 0 {
		t.Fatalf("sideshow %v exit = %d\n%s", args, code, out)
	}
	return out
}

func (e setupEnv) installSkillPack(t *testing.T, name, version string) {
	t.Helper()
	e.mustRun(t, "install", name, "--from", skillSource(t, name, version), "--no-permissions")
}

func (e setupEnv) versionDir(name, version string) string {
	return filepath.Join(e.data, "packs", name, version)
}

func (e setupEnv) skill(name string) string {
	return filepath.Join(e.home, ".claude", "skills", name)
}

func (e setupEnv) registry(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.data, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func wantPresent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if !exists(p) {
			t.Errorf("removed, but should have stayed: %s", p)
		}
	}
}

func wantGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if exists(p) {
			t.Errorf("still present: %s", p)
		}
	}
}

func TestUninstallListsAndRefusesWithoutConsent(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "commands", "sync")
	out, code := e.run(t, "uninstall", "demo")
	wantExit(t, code, out, false)
	wantText(t, out, "would remove", e.versionDir("demo", "1.0.0"), e.skill("demo-hello"), "--yes")
	wantPresent(t, e.versionDir("demo", "1.0.0"), e.skill("demo-hello"))
}

func TestUninstallDryRunRemovesNothing(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "commands", "sync")
	out, code := e.run(t, "uninstall", "demo", "--dry-run")
	wantExit(t, code, out, true)
	wantText(t, out, "would remove", e.versionDir("demo", "1.0.0"))
	wantPresent(t, e.versionDir("demo", "1.0.0"), e.skill("demo-hello"))
}

func TestUninstallRemovesOnlyWhatSideshowRecorded(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.installSkillPack(t, "demo", "1.1.0")
	e.installSkillPack(t, "other", "2.0.0")
	e.mustRun(t, "commands", "sync")
	mine := filepath.Join(e.skill("demo-mine"), "SKILL.md")
	writeSetupFile(t, mine, "# mine\n", 0o644)
	settings := filepath.Join(e.home, ".claude", "settings.json")
	writeSetupFile(t, settings, "{\"mine\": true}\n", 0o644)

	e.mustRun(t, "uninstall", "demo", "--yes")

	wantGone(t, e.versionDir("demo", "1.0.0"), e.versionDir("demo", "1.1.0"),
		filepath.Join(e.data, "packs", "demo"), e.skill("demo-hello"))
	wantPresent(t, e.versionDir("other", "2.0.0"), e.skill("other-hello"), mine)
	if data, err := os.ReadFile(settings); err != nil || string(data) != "{\"mine\": true}\n" {
		t.Errorf("uninstall changed user settings: %q %v", data, err)
	}
	reg := e.registry(t)
	wantText(t, reg, "other")
	if strings.Contains(reg, "demo") {
		t.Errorf("registry still names demo:\n%s", reg)
	}
}

func TestUninstallRefusesTheActiveVersionWhileOthersRemain(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.installSkillPack(t, "demo", "1.1.0")
	e.mustRun(t, "use", "demo", "1.1.0")
	out, code := e.run(t, "uninstall", "demo@1.1.0", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "1.1.0 is the active version", "sideshow use demo")
	wantPresent(t, e.versionDir("demo", "1.0.0"), e.versionDir("demo", "1.1.0"), e.skill("demo-hello"))

	e.mustRun(t, "uninstall", "demo@1.0.0", "--yes")
	wantGone(t, e.versionDir("demo", "1.0.0"))
	wantPresent(t, e.versionDir("demo", "1.1.0"), e.skill("demo-hello"))
}

func TestUninstallRefusesWhileARepoHasItEnabled(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRun(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRun(t, "enable", "vsdd-factory")

	out, code := e.run(t, "uninstall", "vsdd-factory", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "is enabled in", filepath.Base(e.repo), "sideshow deactivate vsdd-factory", "sideshow disable vsdd-factory")
	wantPresent(t, e.versionDir("vsdd-factory", rc1))

	e.mustRun(t, "disable", "vsdd-factory")
	bound := filepath.Join(e.data, "bound", "vsdd-factory", rc1)
	wantPresent(t, bound)
	e.mustRun(t, "uninstall", "vsdd-factory", "--yes")
	wantGone(t, e.versionDir("vsdd-factory", rc1), bound)
}

func TestUninstallRefusesWhatIsNotInstalled(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	for _, tc := range []struct{ arg, says string }{
		{"nosuch", "nosuch is not installed"},
		{"demo@9.9.9", "demo@9.9.9 is not installed"},
		{"../packs", "invalid pack name"},
		{"demo@..", "invalid version"},
	} {
		out, code := e.run(t, "uninstall", tc.arg, "--yes")
		wantExit(t, code, out, false)
		wantText(t, out, tc.says)
	}
	wantPresent(t, e.versionDir("demo", "1.0.0"))
}

// outsideDir is a folder outside the store holding one file that must survive.
func outsideDir(t *testing.T) (dir, file string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "outside")
	file = filepath.Join(dir, "keep.txt")
	writeSetupFile(t, file, "keep\n", 0o644)
	return dir, file
}

func TestUninstallRefusesAVersionThatIsALinkOutOfTheStore(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.installSkillPack(t, "demo", "1.1.0")
	dir, file := outsideDir(t)
	link := e.versionDir("demo", "0.9.0")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"demo@0.9.0", "demo"} {
		out, code := e.run(t, "uninstall", arg, "--yes")
		wantExit(t, code, out, false)
		wantText(t, out, "is a link", link)
	}
	wantPresent(t, file, link, e.versionDir("demo", "1.0.0"))
}

func TestUninstallRefusesARegistryPathOutsideTheStore(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	dir, file := outsideDir(t)
	writeSetupFile(t, filepath.Join(e.data, "registry.yaml"),
		"packs:\n  - name: demo\n    version: 1.0.0\n    path: "+dir+"\n", 0o644)
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "outside the store", dir)
	wantPresent(t, file, e.versionDir("demo", "1.0.0"))
}

func TestUninstallRemovesTheActiveVersionWhenItIsTheLast(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "uninstall", "demo@1.0.0", "--yes")
	wantGone(t, filepath.Join(e.data, "packs", "demo"))
}

func TestUninstallRemovesTheMarkOfAnUnfinishedInstall(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	mark := filepath.Join(e.data, "packs", "demo", ".installing-1.0.0")
	writeSetupFile(t, mark, "", 0o644)
	out := e.mustRun(t, "uninstall", "demo", "--yes")
	wantText(t, out, mark)
	wantGone(t, mark, filepath.Join(e.data, "packs", "demo"))
}

func TestUninstallRemovesOnlyInsideTheStore(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"packs", "bound"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			folder := filepath.Join(e.data, name)
			moved := filepath.Join(t.TempDir(), "elsewhere")
			// A store moved here is read-only; unlock it so cleanup works.
			t.Cleanup(func() {
				_ = filepath.WalkDir(moved, func(p string, d os.DirEntry, err error) error {
					if err == nil && d.IsDir() {
						_ = os.Chmod(p, 0o755)
					}
					return nil
				})
			})
			keep := filepath.Join(moved, "demo", "1.0.0")
			if name == "packs" {
				// The installed version itself, reached through the link.
				if err := os.Rename(folder, moved); err != nil {
					t.Fatal(err)
				}
			} else {
				writeSetupFile(t, filepath.Join(keep, "keep.txt"), "keep\n", 0o644)
				keep = filepath.Join(keep, "keep.txt")
			}
			if err := os.Symlink(moved, folder); err != nil {
				t.Fatal(err)
			}
			out, code := e.run(t, "uninstall", "demo", "--yes")
			wantExit(t, code, out, false)
			wantText(t, out, "outside the store")
			wantPresent(t, keep, e.versionDir("demo", "1.0.0"))
		})
	}
}

// addSynced puts one more entry for demo 1.0.0 at the head of the sync manifest.
func (e setupEnv) addSynced(t *testing.T, path string) {
	t.Helper()
	manifest := filepath.Join(e.data, "sync-manifest.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	entry := "entries:\n    - pack: demo\n      version: 1.0.0\n      kind: skill-dir\n      path: " + path + "\n"
	if !strings.Contains(string(data), "entries:\n") {
		t.Fatalf("no entries in %s:\n%s", manifest, data)
	}
	writeSetupFile(t, manifest, strings.Replace(string(data), "entries:\n", entry, 1), 0o644)
}

func TestUninstallRemovesNoEntryThatIsElsewhereOnDisk(t *testing.T) {
	t.Parallel()
	for name, build := range map[string]func(t *testing.T, e setupEnv, dir string) (entry string){
		"below a linked folder": func(t *testing.T, e setupEnv, dir string) string {
			if err := os.Symlink(dir, e.skill("linked")); err != nil {
				t.Fatal(err)
			}
			return e.skill("linked") + "/victim"
		},
		"up from a linked folder": func(t *testing.T, e setupEnv, dir string) string {
			if err := os.Symlink(filepath.Join(dir, "sub"), e.skill("hop")); err != nil {
				t.Fatal(err)
			}
			return e.skill("hop") + "/../victim"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.installSkillPack(t, "demo", "1.0.0")
			e.mustRun(t, "commands", "sync")
			dir, _ := outsideDir(t)
			victim := filepath.Join(dir, "victim", "file")
			writeSetupFile(t, victim, "keep\n", 0o644)
			writeSetupFile(t, filepath.Join(dir, "sub", "file"), "keep\n", 0o644)
			// "victim" beside a folder of the skills directory, so that the
			// path reads the same whichever way it is resolved.
			writeSetupFile(t, filepath.Join(e.skill("victim"), "own"), "mine\n", 0o644)
			e.addSynced(t, build(t, e, dir))
			out, code := e.run(t, "uninstall", "demo", "--yes")
			wantExit(t, code, out, false)
			wantText(t, out, "nothing was removed")
			wantPresent(t, victim, e.skill("demo-hello"), e.versionDir("demo", "1.0.0"))
		})
	}
}

func TestUninstallWorksWhenTheSkillsFolderIsALink(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	moved := t.TempDir()
	if err := os.MkdirAll(filepath.Join(e.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(e.home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	e.mustRun(t, "commands", "sync")
	wantPresent(t, filepath.Join(moved, "demo-hello"))
	e.mustRun(t, "uninstall", "demo", "--yes")
	wantGone(t, filepath.Join(moved, "demo-hello"), e.versionDir("demo", "1.0.0"))
}

func TestUninstallLeavesTheModeOfAHardLinkedFile(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	_, file := outsideDir(t)
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	dir := e.versionDir("demo", "1.0.0")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(dir, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	e.mustRun(t, "uninstall", "demo", "--yes")
	// The link is not a file install wrote, so it stays, as its target does.
	wantPresent(t, filepath.Join(dir, "linked.txt"))
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o444 {
		t.Errorf("mode of the outside file = %o, want 444", mode)
	}
}

func TestUninstallRefusesARegistryLinkedOutOfTheStore(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "commands", "sync")
	registry := filepath.Join(e.data, "registry.yaml")
	moved := filepath.Join(t.TempDir(), "registry.yaml")
	if err := os.Rename(registry, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, registry); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, "outside the store")
	wantPresent(t, e.skill("demo-hello"), e.versionDir("demo", "1.0.0"))
}

// syncedDemo installs demo 1.0.0 and binds its skill.
func syncedDemo(t *testing.T) setupEnv {
	t.Helper()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "commands", "sync")
	return e
}

// refusedUninstall runs an uninstall that must remove nothing and say why.
func (e setupEnv) refusedUninstall(t *testing.T, arg, say string) {
	t.Helper()
	out, code := e.run(t, "uninstall", arg, "--yes")
	wantExit(t, code, out, false)
	wantText(t, out, say)
	wantPresent(t, e.skill("demo-hello"), e.versionDir("demo", "1.0.0"))
}

func TestUninstallKeepsAndNamesWhatItCannotShowItWrote(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, e setupEnv) (keep string){
		"edited skill": func(t *testing.T, e setupEnv) string {
			p := filepath.Join(e.skill("demo-hello"), "SKILL.md")
			writeSetupFile(t, p, "my edit\n", 0o644)
			return p
		},
		"added file": func(t *testing.T, e setupEnv) string {
			p := filepath.Join(e.skill("demo-hello"), "notes.md")
			writeSetupFile(t, p, "mine\n", 0o644)
			return p
		},
		"recorded path the version does not write": func(t *testing.T, e setupEnv) string {
			p := filepath.Join(e.skill("user-own"), "SKILL.md")
			writeSetupFile(t, p, "mine\n", 0o644)
			e.addSynced(t, e.skill("user-own"))
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := syncedDemo(t)
			keep := change(t, e)
			out := e.mustRun(t, "uninstall", "demo", "--yes")
			wantText(t, out, "kept "+filepath.Dir(keep))
			wantPresent(t, keep)
			wantGone(t, e.versionDir("demo", "1.0.0"))
		})
	}
}

func TestUninstallKeepsAFolderThatIsNotAVersion(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	own := filepath.Join(e.data, "packs", "demo", "notes", "own.txt")
	writeSetupFile(t, own, "mine\n", 0o644)
	out := e.mustRun(t, "uninstall", "demo", "--yes")
	wantText(t, out, "kept "+filepath.Dir(own))
	wantPresent(t, own)
	wantGone(t, e.versionDir("demo", "1.0.0"))
}

func TestUninstallFinishesWhenOnlyTheRegistryEntryIsLeft(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	writeSetupFile(t, filepath.Join(e.data, "kept-registry.yaml"), e.registry(t), 0o644)
	e.mustRun(t, "uninstall", "demo", "--yes")
	data, err := os.ReadFile(filepath.Join(e.data, "kept-registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeSetupFile(t, filepath.Join(e.data, "registry.yaml"), string(data), 0o644)
	e.mustRun(t, "uninstall", "demo", "--yes")
	if strings.Contains(e.registry(t), "demo") {
		t.Errorf("registry still names demo:\n%s", e.registry(t))
	}
}

func TestUninstallChecksBeforeTheFirstRemoval(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		arg, say string
		damage   func(t *testing.T, e setupEnv)
	}{
		"current is a folder": {"demo", "current", func(t *testing.T, e setupEnv) {
			current := filepath.Join(e.data, "packs", "demo", "current")
			if err := os.Rename(current, filepath.Join(t.TempDir(), "current")); err != nil {
				t.Fatal(err)
			}
			writeSetupFile(t, filepath.Join(current, "own"), "mine\n", 0o644)
		}},
		"manifest linked out": {"demo", "sync-manifest.yaml", func(t *testing.T, e setupEnv) {
			manifest := filepath.Join(e.data, "sync-manifest.yaml")
			moved := filepath.Join(t.TempDir(), "sync-manifest.yaml")
			if err := os.Rename(manifest, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, manifest); err != nil {
				t.Fatal(err)
			}
		}},
		"ledger key not clean": {"demo", "repo-bindings.yaml", func(t *testing.T, e setupEnv) {
			writeSetupFile(t, filepath.Join(e.data, "repo-bindings.yaml"),
				"repos:\n  "+e.repo+"/:\n    demo:\n      version: 1.0.0\n      channel: sideshow-native\n", 0o644)
		}},
		"protected folder inside the version": {"demo", "protected", func(t *testing.T, e setupEnv) {
			dir := e.versionDir("demo", "1.0.0")
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeSetupFile(t, filepath.Join(dir, ".factory", "state"), "x\n", 0o644)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := syncedDemo(t)
			c.damage(t, e)
			e.refusedUninstall(t, c.arg, c.say)
		})
	}
}

// On a case-insensitive disk another spelling opens the same folder.
func TestUninstallRefusesAnotherSpellingOfThePack(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	if !exists(filepath.Join(e.data, "packs", "DEMO")) {
		t.Skip("the disk tells the two spellings apart")
	}
	e.refusedUninstall(t, "DEMO", "spelled demo")
}

func TestUninstallRefusesSkillsRecordedUnderAnotherConfigFolder(t *testing.T) {
	t.Parallel()
	e := syncedDemo(t)
	other := filepath.Join(t.TempDir(), "other", "skills", "demo-hello")
	writeSetupFile(t, filepath.Join(other, "SKILL.md"), "x\n", 0o644)
	e.addSynced(t, other)
	e.refusedUninstall(t, "demo", other)
}

func TestUninstallKeepsASkillAnotherPackAlsoRecords(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	for _, name := range []string{"demo", "other"} {
		src := skillSource(t, name, "1.0.0")
		writeSetupFile(t, filepath.Join(src, ".claude", "skills", "shared", "SKILL.md"),
			"---\nname: shared\n---\n\nbody\n", 0o644)
		e.mustRun(t, "install", name, "--from", src, "--no-permissions")
	}
	e.mustRun(t, "commands", "sync")
	out := e.mustRun(t, "uninstall", "demo", "--yes")
	wantText(t, out, "kept "+e.skill("shared"), "another pack")
	wantPresent(t, e.skill("shared"), e.skill("other-hello"))
	wantGone(t, e.skill("demo-hello"))
}

func TestUninstallRemovesTheSyncedCopyOfACustomSkillOnly(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	source := filepath.Join(e.repo, "_demo-custom", "skills", "my-skill", "SKILL.md")
	writeSetupFile(t, source, "---\nname: my-skill\n---\n\nmine\n", 0o644)
	e.mustRun(t, "commands", "sync")
	wantPresent(t, e.skill("my-skill"))
	e.mustRun(t, "uninstall", "demo", "--yes")
	wantGone(t, e.skill("my-skill"), e.skill("demo-hello"))
	wantPresent(t, source)
}
