package pack

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/treehash"
)

// A library is a folder with company.toml at its root. These tests cover how
// Install puts one in the store: under its own name and version, with the
// version stamped, the tree frozen and the tree hash reported.

const libName = "testlib"

// libToml is a company.toml with a source and no version.
const libToml = `# a test library
name = "testlib"
kind = "definitions"
schema = 1
definition_schema = 1
source = { url = "https://example.invalid/testlib.git", contents_tree = "0000000000000000000000000000000000000000" }

[[definitions]]
id = "role/builder"
version = "1.0.0"
`

const libVersion = "2026-11-01-b41d0e2"

var libTomlWithVersion = strings.Replace(libToml, "schema = 1\n", "schema = 1\nversion = \""+libVersion+"\"\n", 1)

// writeLibrary writes a library folder at dir.
func writeLibrary(t *testing.T, dir, toml string) {
	t.Helper()
	writeLibFile(t, filepath.Join(dir, "company.toml"), toml)
	writeLibFile(t, filepath.Join(dir, "roles", "builder.md"), "build things\n")
}

func writeLibFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureGit runs git in a throwaway repo with no remote. The host's git
// config is shut out so the fixture does not depend on it.
func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_COMMITTER_DATE=2026-11-01T12:00:00Z",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitAll makes dir a repo, if it is not one, and commits everything.
func commitAll(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		fixtureGit(t, dir, "init", "-q")
	}
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-q", "-m", "fixture")
}

// gitLibrary returns a repo root and the committed library folder inside it.
func gitLibrary(t *testing.T, toml string) (repo, lib string) {
	t.Helper()
	repo = t.TempDir()
	lib = filepath.Join(repo, "company")
	writeLibrary(t, lib, toml)
	commitAll(t, repo)
	return repo, lib
}

// plainLibrary returns a library folder that is in no git checkout.
func plainLibrary(t *testing.T, toml string) string {
	t.Helper()
	lib := t.TempDir()
	writeLibrary(t, lib, toml)
	return lib
}

func stampedVersion(t *testing.T, repo string) string {
	t.Helper()
	return fixtureGit(t, repo, "log", "-1", "--format=%cs") + "-" + fixtureGit(t, repo, "rev-parse", "HEAD")[:7]
}

func installLib(t *testing.T, src string, opts InstallOptions) (out string, err error) {
	t.Helper()
	out = captureStdout(t, func() { err = Install(libName, src, opts) })
	return out, err
}

func mustInstallLib(t *testing.T, src string, opts InstallOptions) string {
	t.Helper()
	out, err := installLib(t, src, opts)
	if err != nil {
		t.Fatalf("install library: %v", err)
	}
	return out
}

func versionDir(version string) string {
	return filepath.Join(PacksDir(), libName, version)
}

// noVersionFolder fails when the store holds anything for the library that
// marvel would list: any entry whose name does not start with a dot.
func noVersionFolder(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(PacksDir(), libName))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			t.Errorf("store holds %q after a refused install, want no version folder", e.Name())
		}
	}
}

// refused asserts the install failed with an error naming each of wants, and
// that no version folder appeared.
func refused(t *testing.T, src string, opts InstallOptions, wants ...string) {
	t.Helper()
	_, err := installLib(t, src, opts)
	if err == nil {
		t.Fatalf("install succeeded; want a refusal naming %q", wants)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal = %q, want it to contain %q", err, want)
		}
	}
	noVersionFolder(t)
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func registryEntry(t *testing.T) InstalledPack {
	t.Helper()
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range reg.Packs {
		if p.Name == libName {
			return p
		}
	}
	t.Fatalf("registry has no entry for %s", libName)
	return InstalledPack{}
}

func TestLibrary_StampsTheCommitVersionAsDirectoryName(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	version := stampedVersion(t, repo)
	got := readFileString(t, filepath.Join(versionDir(version), "company.toml"))
	if !strings.Contains(got, `version = "`+version+`"`) {
		t.Errorf("installed company.toml does not carry version %q:\n%s", version, got)
	}
	current, err := os.Readlink(filepath.Join(PacksDir(), libName, "current"))
	if err != nil || current != version {
		t.Errorf("current = %q (%v), want %q", current, err, version)
	}
}

func TestLibrary_StampAddsOneLineAndChangesNoOtherByte(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	version := stampedVersion(t, repo)
	got := readFileString(t, filepath.Join(versionDir(version), "company.toml"))
	line := `version = "` + version + `"` + "\n"
	if strings.Count(got, line) != 1 || strings.Replace(got, line, "", 1) != libToml {
		t.Errorf("stamped company.toml differs from the source by more than the version line:\n%s", got)
	}
	if i, j := strings.Index(got, line), strings.Index(got, "[[definitions]]"); i < 0 || i > j {
		t.Errorf("version line at %d is not before the first table at %d", i, j)
	}
	if role := readFileString(t, filepath.Join(versionDir(version), "roles", "builder.md")); role != "build things\n" {
		t.Errorf("role file = %q, want it unchanged", role)
	}
}

func TestLibrary_KeepsAVersionAlreadySet(t *testing.T) {
	freezeSafeHome(t)
	_, lib := gitLibrary(t, libTomlWithVersion)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	if got := readFileString(t, filepath.Join(versionDir(libVersion), "company.toml")); got != libTomlWithVersion {
		t.Errorf("company.toml with a version was rewritten:\n%s", got)
	}
}

func TestLibrary_PrintsAndRecordsMarvelTreeHash(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	out := mustInstallLib(t, lib, InstallOptions{Activate: true})

	version := stampedVersion(t, repo)
	want, err := treehash.Hash(versionDir(version))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, want) {
		t.Errorf("output does not carry the tree hash %s of the installed folder:\n%s", want, out)
	}
	if got := registryEntry(t).TreeSHA256[version]; got != want {
		t.Errorf("registry tree hash = %q, want %q", got, want)
	}
}

func TestLibrary_OneChangedByteChangesTheHash(t *testing.T) {
	var hashes []string
	for _, body := range []string{"build things\n", "build thingz\n"} {
		freezeSafeHome(t)
		lib := plainLibrary(t, libTomlWithVersion)
		writeLibFile(t, filepath.Join(lib, "roles", "builder.md"), body)
		mustInstallLib(t, lib, InstallOptions{Activate: true})
		hashes = append(hashes, registryEntry(t).TreeSHA256[libVersion])
	}
	if hashes[0] == "" || hashes[0] == hashes[1] {
		t.Errorf("tree hashes = %q, want two different hashes", hashes)
	}
}

func TestLibrary_FreezesTheWholeVersionFolder(t *testing.T) {
	freezeSafeHome(t)
	mustInstallLib(t, plainLibrary(t, libTomlWithVersion), InstallOptions{Activate: true})

	for _, rel := range []string{".", "company.toml", "roles", "roles/builder.md"} {
		info, err := os.Stat(filepath.Join(versionDir(libVersion), rel))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s mode = %v, want no write bit", rel, info.Mode().Perm())
		}
	}
}

func TestLibrary_RefusesANameThatIsNotTheInstallName(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, strings.Replace(libTomlWithVersion, `name = "testlib"`, `name = "otherlib"`, 1))
	refused(t, lib, InstallOptions{Activate: true}, "library name mismatch", "otherlib")
}

func TestLibrary_RefusesAVersionThatIsNotASafeFolderName(t *testing.T) {
	for _, version := range []string{"../escape", ".hidden", "a/b", "current", ""} {
		t.Run("v="+version, func(t *testing.T) {
			freezeSafeHome(t)
			lib := plainLibrary(t, strings.Replace(libTomlWithVersion, libVersion, version, 1))
			refused(t, lib, InstallOptions{Activate: true}, "not a safe folder name")
		})
	}
}

func TestLibrary_RefusesACompanyTomlWithNoSource(t *testing.T) {
	freezeSafeHome(t)
	var kept []string
	for _, l := range strings.Split(libToml, "\n") {
		if !strings.HasPrefix(l, "source = ") {
			kept = append(kept, l)
		}
	}
	_, lib := gitLibrary(t, strings.Join(kept, "\n"))
	refused(t, lib, InstallOptions{Activate: true}, "has no source", "build step")
}

func TestLibrary_RefusesAnUncommittedFile(t *testing.T) {
	freezeSafeHome(t)
	_, lib := gitLibrary(t, libToml)
	writeLibFile(t, filepath.Join(lib, "roles", "draft.md"), "not committed\n")
	refused(t, lib, InstallOptions{Activate: true}, "uncommitted or ignored", "roles/draft.md")
}

func TestLibrary_RefusesAnIgnoredFile(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	writeLibFile(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	commitAll(t, repo)
	writeLibFile(t, filepath.Join(lib, "roles", "run.log"), "ignored\n")
	refused(t, lib, InstallOptions{Activate: true}, "uncommitted or ignored", "roles/run.log")
}

// A build step may write the finished library into a folder git does not
// track, inside a checkout or not.
func TestLibrary_AcceptsAnUntrackedBuiltFolderWithAVersion(t *testing.T) {
	freezeSafeHome(t)
	repo, _ := gitLibrary(t, libToml)
	writeLibFile(t, filepath.Join(repo, ".gitignore"), "built/\n")
	commitAll(t, repo)
	built := filepath.Join(repo, "built")
	writeLibrary(t, built, libTomlWithVersion)

	out := mustInstallLib(t, built, InstallOptions{Activate: true})
	if !strings.Contains(out, "could not be checked for uncommitted files") {
		t.Errorf("output does not say the source was unchecked:\n%s", out)
	}
}

func TestLibrary_RefusesAnUntrackedFolderWithNoVersion(t *testing.T) {
	freezeSafeHome(t)
	repo, _ := gitLibrary(t, libToml)
	built := filepath.Join(repo, "built")
	writeLibrary(t, built, libToml)
	refused(t, built, InstallOptions{Activate: true}, "has no version")
}

func TestLibrary_AcceptsAPlainFolderWithAVersion(t *testing.T) {
	freezeSafeHome(t)
	out := mustInstallLib(t, plainLibrary(t, libTomlWithVersion), InstallOptions{Activate: true})
	if !strings.Contains(out, "could not be checked for uncommitted files") {
		t.Errorf("output does not say the source was unchecked:\n%s", out)
	}
}

func TestLibrary_RefusesAPlainFolderWithNoVersion(t *testing.T) {
	freezeSafeHome(t)
	refused(t, plainLibrary(t, libToml), InstallOptions{Activate: true}, "has no version")
}

func TestLibrary_RefusesAnEmptyDirectory(t *testing.T) {
	freezeSafeHome(t)
	_, lib := gitLibrary(t, libToml)
	if err := os.Mkdir(filepath.Join(lib, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	refused(t, lib, InstallOptions{Activate: true}, "empty directory", "templates")
}

func TestLibrary_CopiesARelativeLinkInsideAsALink(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, libTomlWithVersion)
	if err := os.Symlink("builder.md", filepath.Join(lib, "roles", "alias.md")); err != nil {
		t.Fatal(err)
	}
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	got, err := os.Readlink(filepath.Join(versionDir(libVersion), "roles", "alias.md"))
	if err != nil || got != "builder.md" {
		t.Errorf("installed alias.md link = %q (%v), want a link to builder.md", got, err)
	}
}

func TestLibrary_RefusesALinkThatIsNotPlainlyInside(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeLibFile(t, outside, "outside\n")
	cases := map[string]func(lib string) string{
		"absolute": func(lib string) string { return filepath.Join(lib, "roles", "builder.md") },
		"escaping": func(lib string) string {
			rel, err := filepath.Rel(filepath.Join(lib, "roles"), outside)
			if err != nil {
				t.Fatal(err)
			}
			return rel
		},
		"dangling": func(string) string { return "missing.md" },
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			freezeSafeHome(t)
			lib := plainLibrary(t, libTomlWithVersion)
			if err := os.Symlink(target(lib), filepath.Join(lib, "roles", "alias.md")); err != nil {
				t.Fatal(err)
			}
			refused(t, lib, InstallOptions{Activate: true}, "symlink", "alias.md")
		})
	}
}

// A library at the root of its repo must not carry the repo's .git with it.
func TestLibrary_LeavesGitDataOutOfTheStore(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, libToml)
	commitAll(t, lib)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	if _, err := os.Lstat(filepath.Join(versionDir(stampedVersion(t, lib)), ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("installed version holds .git (lstat: %v)", err)
	}
}

func TestLibrary_AFailedCopyLeavesNoVersionAndARetryWorks(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no read bit")
	}
	freezeSafeHome(t)
	lib := plainLibrary(t, libTomlWithVersion)
	role := filepath.Join(lib, "roles", "builder.md")
	if err := os.Chmod(role, 0); err != nil {
		t.Fatal(err)
	}

	_, err := installLib(t, lib, InstallOptions{Activate: true})
	if err == nil {
		t.Fatal("install with an unreadable role file succeeded")
	}
	left := regexp.MustCompile(regexp.QuoteMeta(filepath.Join(PacksDir(), libName, "."+libVersion+".")) + `[^\s:]*\.partial`).FindString(err.Error())
	if left == "" {
		t.Fatalf("error does not name the partial folder that was left: %v", err)
	}
	if _, serr := os.Stat(left); serr != nil {
		t.Errorf("the named partial folder is not there: %v", serr)
	}
	noVersionFolder(t)

	if err := os.Chmod(role, 0o644); err != nil {
		t.Fatal(err)
	}
	mustInstallLib(t, lib, InstallOptions{Activate: true})
	if _, serr := os.Stat(left); serr != nil {
		t.Errorf("the retry removed the leftover: %v", serr)
	}
}

func TestLibrary_RefusesForce(t *testing.T) {
	freezeSafeHome(t)
	refused(t, plainLibrary(t, libTomlWithVersion), InstallOptions{Activate: true, Force: true}, "--force is refused for a library")
}

func TestLibrary_NeverWritesAnInstalledVersionAgain(t *testing.T) {
	freezeSafeHome(t)
	mustInstallLib(t, plainLibrary(t, libTomlWithVersion), InstallOptions{Activate: true})
	second := plainLibrary(t, libTomlWithVersion)
	writeLibFile(t, filepath.Join(second, "roles", "builder.md"), "TAMPERED\n")

	_, err := installLib(t, second, InstallOptions{Activate: true})
	if !errors.Is(err, ErrVersionInstalled) {
		t.Fatalf("second install of one version: err = %v, want ErrVersionInstalled", err)
	}
	if strings.Contains(err.Error(), "re-run with --force") {
		t.Errorf("refusal offers --force for a library: %v", err)
	}
	if got := readFileString(t, filepath.Join(versionDir(libVersion), "roles", "builder.md")); got != "build things\n" {
		t.Errorf("installed role = %q after a refused install", got)
	}
}

func TestLibrary_NoActivateRecordsItsHashAndKeepsTheEarlierOnes(t *testing.T) {
	freezeSafeHome(t)
	const second, third = "2026-11-02-1111111", "2026-11-03-2222222"
	mustInstallLib(t, plainLibrary(t, libTomlWithVersion), InstallOptions{Activate: true})
	mustInstallLib(t, plainLibrary(t, strings.Replace(libTomlWithVersion, libVersion, second, 1)), InstallOptions{})

	entry := registryEntry(t)
	if entry.Version != libVersion {
		t.Errorf("registry version = %q after --no-activate, want %q", entry.Version, libVersion)
	}
	if entry.TreeSHA256[libVersion] == "" || entry.TreeSHA256[second] == "" {
		t.Errorf("tree hashes = %v, want both versions", entry.TreeSHA256)
	}

	mustInstallLib(t, plainLibrary(t, strings.Replace(libTomlWithVersion, libVersion, third, 1)), InstallOptions{Activate: true})
	if got := registryEntry(t).TreeSHA256; len(got) != 3 {
		t.Errorf("tree hashes = %v after an activating install, want all three versions", got)
	}
}

func TestLibrary_RefusesAChangedOrDeletedTrackedFile(t *testing.T) {
	cases := map[string]func(t *testing.T, lib string){
		"changed": func(t *testing.T, lib string) {
			writeLibFile(t, filepath.Join(lib, "roles", "builder.md"), "edited\n")
		},
		"deleted": func(t *testing.T, lib string) {
			// Renamed out of the library, so git reports the file deleted.
			if err := os.Rename(filepath.Join(lib, "roles", "builder.md"), filepath.Join(t.TempDir(), "builder.md")); err != nil {
				t.Fatal(err)
			}
			writeLibFile(t, filepath.Join(lib, "roles", "keep.md"), "keeps the folder\n")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			freezeSafeHome(t)
			_, lib := gitLibrary(t, libToml)
			change(t, lib)
			refused(t, lib, InstallOptions{Activate: true}, "uncommitted or ignored", "roles/")
		})
	}
}

func TestLibrary_IgnoresChangesOutsideTheLibraryFolder(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	writeLibFile(t, filepath.Join(repo, "notes.md"), "not part of the library\n")
	mustInstallLib(t, lib, InstallOptions{Activate: true})
}

// The shape of a real definitions library: a comment, [source] as a table and
// entries that each carry their own version.
func TestLibrary_StampsAboveTablesAndIgnoresEntryVersions(t *testing.T) {
	const toml = `# Written by hand. The build stamps the version.
name = "testlib"
kind = "definitions"
schema = 1
definition_schema = 1

[source]
url = "https://example.invalid/testlib.git"
contents_tree = "0000000000000000000000000000000000000000"

[[definitions]]
id = "role/builder"
version = "1.0.0"

[[definitions]]
id = "role/reviewer"
version = "2.0.0"
`
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, toml)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	version := stampedVersion(t, repo)
	got := readFileString(t, filepath.Join(versionDir(version), "company.toml"))
	line := `version = "` + version + `"` + "\n"
	if strings.Replace(got, line, "", 1) != toml {
		t.Fatalf("stamped company.toml differs by more than the version line:\n%s", got)
	}
	if !strings.HasPrefix(got, "# Written by hand. The build stamps the version.\n"+line) {
		t.Errorf("version line is not just below the opening comment:\n%s", got)
	}
	if i, j := strings.Index(got, line), strings.Index(got, "[source]"); i > j {
		t.Errorf("version line at %d is inside a table that starts at %d", i, j)
	}
}

func TestLibrary_CompanyTomlWinsOverPackYaml(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, libTomlWithVersion)
	writeLibFile(t, filepath.Join(lib, "pack.yaml"), "name: testlib\nversion: 9.9.9\n")
	mustInstallLib(t, lib, InstallOptions{Activate: true})
	if got := registryEntry(t); got.Version != libVersion || got.TreeSHA256[libVersion] == "" {
		t.Errorf("registry entry = %+v, want a library install at %s", got, libVersion)
	}
}

func TestLibrary_RefusesAPackYamlThatNamesAnotherPack(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, libTomlWithVersion)
	writeLibFile(t, filepath.Join(lib, "pack.yaml"), "name: otherpack\n")
	refused(t, lib, InstallOptions{Activate: true}, "pack name mismatch", "otherpack")
}

// In a git worktree .git is a file, not a folder.
func TestLibrary_LeavesAWorktreeGitFileOutOfTheStore(t *testing.T) {
	freezeSafeHome(t)
	main := plainLibrary(t, libToml)
	commitAll(t, main)
	lib := filepath.Join(t.TempDir(), "wt")
	fixtureGit(t, main, "worktree", "add", "-q", "--detach", lib)
	mustInstallLib(t, lib, InstallOptions{Activate: true})

	if _, err := os.Lstat(filepath.Join(versionDir(stampedVersion(t, lib)), ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("installed version holds .git (lstat: %v)", err)
	}
}

func TestLibrary_RefusesWhatItCannotInstallFaithfully(t *testing.T) {
	symlink := func(t *testing.T, target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		arm  func(t *testing.T, lib string)
		want string
	}{
		{"company.toml is a link", func(t *testing.T, lib string) {
			if err := os.Rename(filepath.Join(lib, "company.toml"), filepath.Join(lib, "real.toml")); err != nil {
				t.Fatal(err)
			}
			symlink(t, "real.toml", filepath.Join(lib, "company.toml"))
		}, "is not a regular file"},
		{"a link that leaves through another link", func(t *testing.T, lib string) {
			writeLibFile(t, filepath.Join(lib, "..", "outside.md"), "outside\n")
			symlink(t, ".", filepath.Join(lib, "self"))
			symlink(t, "self/../outside.md", filepath.Join(lib, "through.md"))
		}, "leads out of the library"},
		{"a named pipe", func(t *testing.T, lib string) {
			if out, err := exec.Command("mkfifo", filepath.Join(lib, "pipe")).CombinedOutput(); err != nil {
				t.Skipf("mkfifo: %v %s", err, out)
			}
		}, "is not a file, a directory or a symlink"},
		{"an unknown pack kind", func(t *testing.T, lib string) {
			writeLibFile(t, filepath.Join(lib, "pack.yaml"), "name: testlib\nkind: nonsense\n")
		}, "unknown pack kind"},
		{"a listed executable that is not one", func(t *testing.T, lib string) {
			writeLibFile(t, filepath.Join(lib, "exec-manifest.txt"), "roles/builder.md\n")
		}, "not executable"},
		{"a checkout git cannot read", func(t *testing.T, lib string) {
			commitAll(t, lib)
			writeLibFile(t, filepath.Join(lib, ".git", "config"), "[broken\n")
		}, "git rev-parse"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			freezeSafeHome(t)
			lib := filepath.Join(t.TempDir(), "lib")
			writeLibrary(t, lib, libTomlWithVersion)
			c.arm(t, lib)
			refused(t, lib, InstallOptions{Activate: true}, c.want)
		})
	}
}

func TestLibrary_RefusesANameThatIsNotAFolderName(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, strings.Replace(libTomlWithVersion, `name = "testlib"`, `name = "a/b"`, 1))
	err := Install("a/b", lib, InstallOptions{Activate: true})
	if err == nil || !strings.Contains(err.Error(), "not a safe folder name") {
		t.Errorf("install of a library named a/b: err = %v", err)
	}
}

func TestLibrary_ReadsTheSourceRepoNotTheOneTheEnvironmentNames(t *testing.T) {
	freezeSafeHome(t)
	repo, lib := gitLibrary(t, libToml)
	want := stampedVersion(t, repo)
	other := plainLibrary(t, libToml)
	commitAll(t, other)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)

	mustInstallLib(t, lib, InstallOptions{Activate: true})
	if got := registryEntry(t).Version; got != want {
		t.Errorf("version = %q, want %q from the source repo", got, want)
	}
}

func TestLibrary_StampKeepsAByteOrderMarkAndLineEndings(t *testing.T) {
	got, err := stampVersion([]byte("\ufeff# c\r\nname = \"testlib\"\r\n"), libVersion)
	want := "\ufeff# c\r\nversion = \"" + libVersion + "\"\r\nname = \"testlib\"\r\n"
	if err != nil || string(got) != want {
		t.Errorf("stamped = %q (%v), want %q", got, err, want)
	}
}

func TestLibrary_InstallsWithoutGitOnThePath(t *testing.T) {
	freezeSafeHome(t)
	lib := plainLibrary(t, libTomlWithVersion)
	t.Setenv("PATH", t.TempDir())
	mustInstallLib(t, lib, InstallOptions{Activate: true})
}

func TestLibrary_AFirstInstallActivatesEvenWithoutActivate(t *testing.T) {
	freezeSafeHome(t)
	mustInstallLib(t, plainLibrary(t, libTomlWithVersion), InstallOptions{})
	current, err := os.Readlink(filepath.Join(PacksDir(), libName, "current"))
	if err != nil || current != libVersion {
		t.Errorf("current = %q (%v), want %q", current, err, libVersion)
	}
}
