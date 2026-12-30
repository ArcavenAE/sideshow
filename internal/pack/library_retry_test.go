package pack

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/treehash"
)

const (
	nextVersion = "2026-11-02-1111111"
	roleFile    = "roles/builder.md"
)

func versionedLibrary(t *testing.T, version string) string {
	t.Helper()
	return plainLibrary(t, strings.Replace(libTomlWithVersion, libVersion, version, 1))
}

func currentVersion(t *testing.T) string {
	t.Helper()
	current, err := os.Readlink(filepath.Join(PacksDir(), libName, "current"))
	if err != nil {
		t.Fatal(err)
	}
	return current
}

// finished asserts that version is in the store, frozen, recorded with its own
// hash and current.
func finished(t *testing.T, version string) {
	t.Helper()
	want, err := treehash.Hash(versionDir(version))
	if err != nil {
		t.Fatal(err)
	}
	entry := registryEntry(t)
	if entry.TreeSHA256[version] != want || entry.Version != version || currentVersion(t) != version {
		t.Errorf("entry = %+v, current = %q; want %s recorded with %s and current", entry, currentVersion(t), version, want)
	}
	if info, err := os.Stat(versionDir(version)); err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Errorf("version folder is not frozen (%v)", err)
	}
}

func failedInstall(t *testing.T, src string, wants ...string) {
	t.Helper()
	out, err := installLib(t, src, InstallOptions{Activate: true})
	if err == nil {
		t.Fatal("install succeeded; want the injected failure")
	}
	for _, want := range wants {
		if !strings.Contains(out+err.Error(), want) {
			t.Errorf("output and error lack %q:\n%s\n%v", want, out, err)
		}
	}
	if strings.Contains(err.Error(), ".partial") {
		t.Errorf("error names a .partial folder after the rename: %v", err)
	}
}

func TestLibrary_AFailedLastFreezeIsFinishedByARetry(t *testing.T) {
	freezeSafeHome(t)
	src := versionedLibrary(t, libVersion)
	real := freezeTop
	t.Cleanup(func() { freezeTop = real })
	freezeTop = func(string) error { return errors.New("no chmod") }
	failedInstall(t, src, versionDir(libVersion), "there is no current link")

	freezeTop = real
	mustInstallLib(t, src, InstallOptions{Activate: true})
	finished(t, libVersion)
}

func TestLibrary_AFailedActivationIsFinishedByARetry(t *testing.T) {
	freezeSafeHome(t)
	current := filepath.Join(PacksDir(), libName, "current")
	writeLibFile(t, filepath.Join(current, "in-the-way"), "x")
	src := versionedLibrary(t, libVersion)
	failedInstall(t, src, versionDir(libVersion), "there is no current link", "Tree hash: ")

	if err := os.Rename(current, filepath.Join(t.TempDir(), "aside")); err != nil {
		t.Fatal(err)
	}
	mustInstallLib(t, src, InstallOptions{Activate: true})
	finished(t, libVersion)
}

func TestLibrary_AFailedRegistryWriteIsFinishedByARetry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the write bit")
	}
	for name, retry := range map[string]InstallOptions{"activate": {Activate: true}, "no-activate": {}} {
		t.Run(name, func(t *testing.T) {
			freezeSafeHome(t)
			mustInstallLib(t, versionedLibrary(t, libVersion), InstallOptions{Activate: true})
			src := versionedLibrary(t, nextVersion)
			if err := os.Chmod(SideshowDir(), 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(SideshowDir(), 0o755) })
			failedInstall(t, src, versionDir(nextVersion), "current points at "+nextVersion, "Tree hash: ")
			// current was moved by the attempt before this one.
			failedInstall(t, src, "current points at "+nextVersion)

			if err := os.Chmod(SideshowDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			mustInstallLib(t, src, retry)
			finished(t, nextVersion)
		})
	}
}

func TestLibrary_ARetryFromAChangedSourceChangesNothing(t *testing.T) {
	freezeSafeHome(t)
	current := filepath.Join(PacksDir(), libName, "current")
	writeLibFile(t, filepath.Join(current, "in-the-way"), "x")
	src := versionedLibrary(t, libVersion)
	failedInstall(t, src)
	if err := os.Rename(current, filepath.Join(t.TempDir(), "aside")); err != nil {
		t.Fatal(err)
	}

	writeLibFile(t, filepath.Join(src, roleFile), "changed\n")
	_, err := installLib(t, src, InstallOptions{Activate: true})
	if !errors.Is(err, ErrVersionInstalled) || !strings.Contains(err.Error(), "differs from the source") {
		t.Errorf("err = %v, want a refusal that the stored folder differs from the source", err)
	}
	if _, err := os.Lstat(current); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("current was made by a refused retry (%v)", err)
	}
	if reg, err := LoadRegistry(); err != nil || len(reg.Packs) != 0 {
		t.Errorf("registry = %+v (%v), want it unchanged", reg, err)
	}
	if got := readFileString(t, filepath.Join(versionDir(libVersion), roleFile)); got != "build things\n" {
		t.Errorf("stored role = %q, want it unchanged", got)
	}
}

func TestLibrary_NotesACurrentVersionWithNoRecordedHash(t *testing.T) {
	freezeSafeHome(t)
	mustInstallLib(t, versionedLibrary(t, libVersion), InstallOptions{Activate: true})
	// The registry no longer knows the library; the store and current remain.
	if err := os.Rename(RegistryPath(), RegistryPath()+".aside"); err != nil {
		t.Fatal(err)
	}
	out := mustInstallLib(t, versionedLibrary(t, nextVersion), InstallOptions{})

	if !strings.Contains(out, "current points at "+libVersion+", which has no recorded tree hash") {
		t.Errorf("output does not name the version with no recorded hash:\n%s", out)
	}
	if got := registryEntry(t); got.Version != libVersion || got.TreeSHA256[libVersion] != "" {
		t.Errorf("entry = %+v, want current %s and no hash recorded for it", got, libVersion)
	}
}

// gitCase commits a library, arms a state git status calls clean, and expects
// a refusal naming the file.
func gitCase(t *testing.T, want string, before, after func(t *testing.T, repo, lib string)) {
	t.Helper()
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	if before != nil {
		before(t, repo, lib)
		commitAll(t, repo)
	}
	after(t, repo, lib)
	if out := fixtureGit(t, repo, "status", "--porcelain"); out != "" {
		t.Logf("git status already reports this here:\n%s", out)
	}
	refused(t, lib, InstallOptions{Activate: true}, want)
}

func TestLibrary_RefusesAFolderThatIsNotWhatHeadHolds(t *testing.T) {
	edit := func(t *testing.T, lib string) { writeLibFile(t, filepath.Join(lib, roleFile), "edited\n") }
	t.Run("skip-worktree", func(t *testing.T) {
		gitCase(t, "skip-worktree", nil, func(t *testing.T, repo, lib string) {
			fixtureGit(t, repo, "update-index", "--skip-worktree", "company/"+roleFile)
			edit(t, lib)
		})
	})
	t.Run("assume-unchanged", func(t *testing.T) {
		gitCase(t, "assume-unchanged", nil, func(t *testing.T, repo, lib string) {
			fixtureGit(t, repo, "update-index", "--assume-unchanged", "company/"+roleFile)
			edit(t, lib)
		})
	})
	t.Run("submodule", func(t *testing.T) {
		gitCase(t, "submodule", nil, func(t *testing.T, repo, lib string) {
			head := fixtureGit(t, repo, "rev-parse", "HEAD")
			fixtureGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+head+",company/sub")
			fixtureGit(t, repo, "commit", "-q", "-m", "gitlink")
			if err := os.Mkdir(filepath.Join(lib, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("link checked out as a file", func(t *testing.T) {
		gitCase(t, "is a symlink in git", func(t *testing.T, _, lib string) {
			if err := os.Symlink("builder.md", filepath.Join(lib, "roles", "alias.md")); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, repo, lib string) {
			fixtureGit(t, repo, "config", "core.symlinks", "false")
			alias := filepath.Join(lib, "roles", "alias.md")
			if err := os.Rename(alias, filepath.Join(t.TempDir(), "alias")); err != nil {
				t.Fatal(err)
			}
			writeLibFile(t, alias, "builder.md")
		})
	})
	t.Run("executable bit git does not see", func(t *testing.T) {
		gitCase(t, "executable bit", nil, func(t *testing.T, repo, lib string) {
			fixtureGit(t, repo, "config", "core.fileMode", "false")
			if err := os.Chmod(filepath.Join(lib, roleFile), 0o755); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("name differing in case", func(t *testing.T) {
		gitCase(t, "uilder.md", nil, func(t *testing.T, _, lib string) {
			if err := os.Rename(filepath.Join(lib, roleFile), filepath.Join(lib, "roles", "Builder.md")); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func TestLibrary_ReadsTheVersionWithSignaturesShownInLogs(t *testing.T) {
	freezeSafeHome(t)
	key := filepath.Join(t.TempDir(), "fixture-key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Skipf("ssh-keygen: %v %s", err, out)
	}
	repo, lib := gitLibrary(t, libToml)
	for k, v := range map[string]string{"gpg.format": "ssh", "user.signingkey": key, "log.showSignature": "true"} {
		fixtureGit(t, repo, "config", k, v)
	}
	writeLibFile(t, filepath.Join(lib, "roles", "more.md"), "more\n")
	fixtureGit(t, repo, "add", "-A")
	fixtureGit(t, repo, "commit", "-q", "-S", "-m", "signed fixture")
	want := fixtureGit(t, repo, "log", "--no-show-signature", "-1", "--format=%cs") + "-" + fixtureGit(t, repo, "rev-parse", "HEAD")[:7]

	mustInstallLib(t, lib, InstallOptions{Activate: true})
	if got := registryEntry(t).Version; got != want {
		t.Errorf("version = %q, want %q", got, want)
	}
}

func TestLibrary_RefusesAGitFileThatPointsNowhere(t *testing.T) {
	freezeSafeHome(t)
	lib := versionedLibrary(t, libVersion)
	writeLibFile(t, filepath.Join(lib, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "gone")+"\n")
	// The wording differs between git versions; the failed call is what counts.
	refused(t, lib, InstallOptions{Activate: true}, "git rev-parse")
}

func TestLibrary_AnOrdinaryInstallKeepsTheRecordedHashes(t *testing.T) {
	freezeSafeHome(t)
	mustInstallLib(t, versionedLibrary(t, libVersion), InstallOptions{Activate: true})
	want := registryEntry(t).TreeSHA256[libVersion]
	pack := t.TempDir()
	writeLibFile(t, filepath.Join(pack, "pack.yaml"), "name: testlib\nversion: 9.9.9\n")
	mustInstallLib(t, pack, InstallOptions{Activate: true})

	if got := registryEntry(t).TreeSHA256[libVersion]; got != want {
		t.Errorf("tree hash after an ordinary install = %q, want %q", got, want)
	}
}

func TestValidateShape_NamesTheLibraryForm(t *testing.T) {
	err := ValidateShape(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "company.toml") {
		t.Errorf("err = %v, want it to name company.toml", err)
	}
}

// A finished version is refused outright, even from the source that made it.
func TestLibrary_RefusesARecordedVersionFromTheSameSource(t *testing.T) {
	freezeSafeHome(t)
	src := versionedLibrary(t, libVersion)
	mustInstallLib(t, src, InstallOptions{Activate: true})

	out, err := installLib(t, src, InstallOptions{Activate: true})
	if !errors.Is(err, ErrVersionInstalled) {
		t.Fatalf("err = %v, want ErrVersionInstalled", err)
	}
	if strings.Contains(out, "Installing ") {
		t.Errorf("a refused install started copying:\n%s", out)
	}
}

// frozenFailure leaves a version in the store with no recorded hash.
func frozenFailure(t *testing.T) string {
	t.Helper()
	freezeSafeHome(t)
	src := versionedLibrary(t, libVersion)
	real := freezeTop
	t.Cleanup(func() { freezeTop = real })
	freezeTop = func(string) error { return errors.New("no chmod") }
	failedInstall(t, src)
	freezeTop = real
	return src
}

func chmodStored(t *testing.T, rel string, change func(os.FileMode) os.FileMode) os.FileMode {
	t.Helper()
	path := filepath.Join(versionDir(libVersion), rel)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	next := change(info.Mode().Perm())
	if err := os.Chmod(path, next); err != nil {
		t.Fatal(err)
	}
	return next
}

func TestLibrary_ARetryRefusesAChangedExecutableBit(t *testing.T) {
	src := frozenFailure(t)
	mode := chmodStored(t, roleFile, func(m os.FileMode) os.FileMode { return m ^ 0o100 })

	_, err := installLib(t, src, InstallOptions{Activate: true})
	if !errors.Is(err, ErrVersionInstalled) || !strings.Contains(err.Error(), "builder.md") {
		t.Errorf("err = %v, want a refusal that names the file", err)
	}
	if reg, err := LoadRegistry(); err != nil || len(reg.Packs) != 0 {
		t.Errorf("registry = %+v (%v), want nothing recorded", reg, err)
	}
	if _, err := os.Lstat(filepath.Join(PacksDir(), libName, "current")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("current was made by a refused retry (%v)", err)
	}
	if info, err := os.Stat(filepath.Join(versionDir(libVersion), roleFile)); err != nil || info.Mode().Perm() != mode {
		t.Errorf("the file's mode changed (%v)", err)
	}
}

func TestLibrary_ARetryFreezesTheWholeStoredFolder(t *testing.T) {
	src := frozenFailure(t)
	writable := func(m os.FileMode) os.FileMode { return m | 0o200 }
	chmodStored(t, filepath.Dir(roleFile), writable)
	chmodStored(t, roleFile, writable)

	mustInstallLib(t, src, InstallOptions{Activate: true})
	finished(t, libVersion)
	err := filepath.WalkDir(versionDir(libVersion), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s still has a write bit", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Not parallel: it swaps os.Stderr.
func TestLibrary_AnUnreadableCurrentIsAWarning(t *testing.T) {
	freezeSafeHome(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	real := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = real })
	noteErr := noteUnrecordedCurrent(libName)
	os.Stderr = real
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if noteErr != nil {
		t.Errorf("err = %v, want none for a finished install", noteErr)
	}
	if !strings.Contains(string(out), "warning:") {
		t.Errorf("no warning on stderr: %q", out)
	}
}
