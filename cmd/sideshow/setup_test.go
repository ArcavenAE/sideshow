package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// These tests drive the built binary, so they describe `sideshow setup` as a
// second developer runs it: a clone with a committed sideshow.lock, an empty
// machine, and a scratch home. No test reads or writes a real home.

type setupEnv struct {
	bin, home, data, repo string
}

func newSetupEnv(t *testing.T) setupEnv {
	t.Helper()
	root := t.TempDir()
	e := setupEnv{
		bin:  filepath.Join(root, "sideshow"),
		home: filepath.Join(root, "home"),
		data: filepath.Join(root, "data"),
		repo: filepath.Join(root, "repo"),
	}
	for _, d := range []string{e.home, e.data, e.repo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "build", "-o", e.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// The store is frozen read-only; unlock it so TempDir cleanup works.
	t.Cleanup(func() {
		_ = filepath.WalkDir(e.data, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return e
}

// run executes the binary in the repo with only the scratch environment.
func (e setupEnv) run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Dir = e.repo
	cmd.Env = []string{
		"HOME=" + e.home,
		"SIDESHOW_HOME=" + e.data,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(e.home, ".claude"),
		"PATH=" + os.Getenv("PATH"),
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode()
	}
	if err != nil {
		t.Fatalf("run sideshow %v: %v", args, err)
	}
	return string(out), 0
}

func writeSetupFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func setupPlatform(t *testing.T) string {
	t.Helper()
	p, ok := map[string]string{
		"darwin/arm64": "darwin-arm64",
		"darwin/amd64": "darwin-x64",
		"linux/arm64":  "linux-arm64",
		"linux/amd64":  "linux-x64",
	}[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		t.Skip("no canonical platform tuple here")
	}
	return p
}

// pluginSource writes an unsigned plugin-shaped pack that enable accepts.
func pluginSource(t *testing.T, version string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "vsdd-factory-"+version)
	platform := setupPlatform(t)
	writeSetupFile(t, filepath.Join(src, "pack.yaml"),
		"name: vsdd-factory\nversion: "+version+"\nactivation:\n  per_repo_required: true\n  mechanism: repo-bindings\n", 0o644)
	writeSetupFile(t, filepath.Join(src, ".claude-plugin", "plugin.json"),
		`{"name": "vsdd-factory", "version": "`+version+`"}`, 0o644)
	writeSetupFile(t, filepath.Join(src, "skills", "jira", "SKILL.md"), "---\nname: jira\n---\n\nbody\n", 0o644)
	writeSetupFile(t, filepath.Join(src, "agents", "github-ops.md"), "---\nname: github-ops\n---\n\nbody\n", 0o644)
	writeSetupFile(t, filepath.Join(src, "hooks", "dispatcher", "bin", platform, "factory-dispatcher"), "#!/bin/sh\nexit 0\n", 0o755)
	writeSetupFile(t, filepath.Join(src, "hooks", "hooks.json."+platform),
		`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/hooks/dispatcher/bin/`+platform+`/factory-dispatcher"}]}]}}`, 0o644)
	return src
}

func lockFor(version string, activation bool, extra string) string {
	required := "false"
	if activation {
		required = "true"
	}
	return "schema_version = \"0.1.0\"\n\n[packs.vsdd-factory]\nversion = \"" + version +
		"\"\nactivation_required = " + required + "\n" + extra
}

func (e setupEnv) lock(t *testing.T, content string) {
	t.Helper()
	writeSetupFile(t, filepath.Join(e.repo, "sideshow.lock"), content, 0o644)
}

const rc1, rc2 = "1.0.0-rc.1", "1.0.0-rc.2"

func (e setupEnv) ledger(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.data, "repo-bindings.yaml"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func (e setupEnv) installed(version string) bool {
	_, err := os.Stat(filepath.Join(e.data, "packs", "vsdd-factory", version))
	return err == nil
}

func wantExit(t *testing.T, code int, out string, ok bool) {
	t.Helper()
	if ok && code != 0 {
		t.Fatalf("command exit = %d, want 0\n%s", code, out)
	}
	if !ok && code == 0 {
		t.Fatalf("command exit = 0, want a refusal\n%s", out)
	}
}

func wantText(t *testing.T, out string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(out, s) {
			t.Errorf("output does not say %q\n%s", s, out)
		}
	}
}

func TestSetupWithoutALockNamesTheFile(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "sideshow.lock")
}

func TestSetupMissingPackWithoutASourceSaysHowToGetIt(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "vsdd-factory "+rc1+" is not installed", "--from vsdd-factory=")
	if e.installed(rc1) || e.ledger(t) != "" {
		t.Errorf("a refused setup wrote to the store or the ledger")
	}
}

func TestSetupInstallsAndEnablesFromASource(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	if !e.installed(rc1) {
		t.Errorf("%s is not in the store", rc1)
	}
	wantText(t, e.ledger(t), "version: "+rc1)
	wantText(t, out, "sideshow activate vsdd-factory")
	for _, p := range []string{filepath.Join(".claude", "skills", "vsdd-factory-jira"), filepath.Join("plugins", "vsdd-factory")} {
		if _, err := os.Stat(filepath.Join(e.repo, p)); err != nil {
			t.Errorf("enable did not bind %s: %v", p, err)
		}
	}
	if agents, err := os.ReadDir(filepath.Join(e.repo, ".claude", "agents")); err != nil || len(agents) == 0 {
		t.Errorf("enable bound no agents: %v", err)
	}
	settings, err := os.ReadFile(filepath.Join(e.repo, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatalf("enable wrote no local settings: %v", err)
	}
	if strings.Contains(string(settings), `"agent"`) {
		t.Errorf("setup flipped the repo default agent; activation is the developer's choice")
	}
	if _, err := os.Stat(filepath.Join(e.repo, ".claude", "settings.json")); err == nil {
		t.Errorf("setup wrote the repo's committed settings.json; machine paths belong in settings.local.json")
	}
	if _, err := os.Stat(filepath.Join(e.home, ".claude", "settings.json")); err == nil {
		t.Errorf("setup wrote user-scope Claude settings")
	}
}

func TestSetupTwiceChangesNothingTheSecondTime(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	from := "vsdd-factory=" + pluginSource(t, rc1)
	out, code := e.run(t, "setup", "--from", from)
	wantExit(t, code, out, true)
	before := e.ledger(t)
	out, code = e.run(t, "setup")
	wantExit(t, code, out, true)
	wantText(t, out, "already enabled")
	if after := e.ledger(t); after != before {
		t.Errorf("second setup changed the ledger:\n%s\nwas:\n%s", after, before)
	}
}

func TestSetupRefusesWhenAnotherVersionIsEnabledHere(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	e.lock(t, lockFor(rc2, true, ""))
	out, code = e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc2))
	wantExit(t, code, out, false)
	wantText(t, out, "sideshow disable vsdd-factory", rc1, rc2)
	wantText(t, e.ledger(t), "version: "+rc1)
}

func TestSetupRefusesASourceAtAnotherVersion(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc2))
	wantExit(t, code, out, false)
	wantText(t, out, "sideshow.lock pins "+rc1, rc2)
	if e.installed(rc2) || e.installed(rc1) {
		t.Errorf("a source at the wrong version reached the store")
	}
}

func TestSetupRefusesAPinItCannotCheck(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, "sha256 = \""+strings.Repeat("a", 64)+"\"\n"))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "sha256", "signed release")
	if e.installed(rc1) {
		t.Errorf("an unverifiable source reached the store")
	}
}

func TestSetupDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--dry-run", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	wantText(t, out, "would install vsdd-factory "+rc1, "would enable vsdd-factory "+rc1)
	if e.installed(rc1) || e.ledger(t) != "" {
		t.Errorf("dry run wrote to the store or the ledger")
	}
	if _, err := os.Stat(filepath.Join(e.repo, ".claude")); err == nil {
		t.Errorf("dry run wrote into the repo")
	}
}

func TestSetupWithoutActivationInstallsAndStops(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, false, ""))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	if !e.installed(rc1) {
		t.Errorf("%s is not in the store", rc1)
	}
	if e.ledger(t) != "" {
		t.Errorf("activation_required = false still enabled the pack")
	}
}

func TestSetupRefusesALockItCannotRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ lock, says string }{
		"unknown schema": {"schema_version = \"9.0.0\"\n", "schema_version"},
		"unknown key":    {lockFor(rc1, true, "verison = \"typo\"\n"), "verison"},
		"no version":     {"schema_version = \"0.1.0\"\n[packs.vsdd-factory]\nactivation_required = true\n", "has no version"},
		"path in name":   {"schema_version = \"0.1.0\"\n[packs.\"../x\"]\nversion = \"1.0.0\"\n", "pack name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.lock(t, tc.lock)
			out, code := e.run(t, "setup")
			wantExit(t, code, out, false)
			wantText(t, out, tc.says)
		})
	}
}

// partialInstall makes one file of a source unreadable, runs setup so the copy
// stops part way, then restores the file.
func (e setupEnv) partialInstall(t *testing.T, src string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads an unreadable file, so the copy cannot be made to fail")
	}
	blocked := filepath.Join(src, "skills", "jira", "SKILL.md")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, false)
	if err := os.Chmod(blocked, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSetupDoesNotTakeAPartialInstallAsInstalled(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	src := pluginSource(t, rc1)
	e.partialInstall(t, src)

	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "did not finish", "sideshow install vsdd-factory --from")
	if e.ledger(t) != "" {
		t.Errorf("a partial store copy was enabled")
	}

	out, code = e.run(t, "setup", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, false)
	wantText(t, out, "did not finish", "sideshow install vsdd-factory --from "+src+" --force")
	if e.ledger(t) != "" {
		t.Errorf("setup wrote over a partial store copy by itself")
	}

	e.mustRunSetup(t, "install", "vsdd-factory", "--from", src, "--force", "--no-permissions")
	e.mustRunSetup(t, "setup")
}

func TestSetupDoesNotTrustALedgerRowWithNothingInTheRepo(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)

	// A fresh clone at the same path: the ledger row stays, the files do not.
	if err := os.Rename(e.repo, e.repo+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.repo, 0o755); err != nil {
		t.Fatal(err)
	}
	e.lock(t, lockFor(rc1, true, ""))

	out, code = e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "missing from this repo", "sideshow disable vsdd-factory")
	if strings.Contains(out, "already enabled") {
		t.Errorf("setup called an empty repo enabled:\n%s", out)
	}

	e.mustRunSetup(t, "disable", "vsdd-factory")
	e.mustRunSetup(t, "setup")
}

func (e setupEnv) mustRunSetup(t *testing.T, args ...string) {
	t.Helper()
	out, code := e.run(t, args...)
	wantExit(t, code, out, true)
}

func TestSetupRefusesActivationForASourceEnableCannotBind(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	src := filepath.Join(t.TempDir(), "plain")
	writeSetupFile(t, filepath.Join(src, "pack.yaml"), "name: vsdd-factory\nversion: "+rc1+"\n", 0o644)
	out, code := e.run(t, "setup", "--dry-run", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, false)
	wantText(t, out, "not a plugin-layout pack")
	out, code = e.run(t, "setup", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, false)
	if e.installed(rc1) {
		t.Errorf("a pack setup cannot enable was installed anyway")
	}
}

func TestSetupDryRunSaysWritingCanStillFail(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--dry-run", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	wantText(t, out, "writing can still fail on the real run")
}

// nothingChanged fails if setup wrote to the store, registry, ledger or repo.
func (e setupEnv) nothingChanged(t *testing.T) {
	t.Helper()
	for _, p := range []string{
		filepath.Join(e.data, "packs"), filepath.Join(e.data, "registry.yaml"),
		filepath.Join(e.data, "repo-bindings.yaml"), filepath.Join(e.repo, ".claude"), filepath.Join(e.repo, "plugins"),
	} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("a refused setup left %s", p)
		}
	}
}

func TestSetupChecksEveryPackBeforeWritingAny(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, false, "\n[packs.zeta]\nversion = \"2.0.0\"\n"))
	bad := filepath.Join(t.TempDir(), "zeta")
	writeSetupFile(t, filepath.Join(bad, "package.json"), `{"version": "2.0.0"}`, 0o644)
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		args := append([]string{"setup", "--from", "vsdd-factory=" + pluginSource(t, rc1), "--from", "zeta=" + bad}, extra...)
		out, code := e.run(t, args...)
		wantExit(t, code, out, false)
		wantText(t, out, "setup changed nothing", "zeta")
		e.nothingChanged(t)
	}
}

func TestSetupRunsEnableChecksBeforeInstalling(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	src := pluginSource(t, rc1)
	bin := filepath.Join(src, "hooks", "dispatcher", "bin", setupPlatform(t), "factory-dispatcher")
	if err := os.Chmod(bin, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		out, code := e.run(t, append([]string{"setup", "--from", "vsdd-factory=" + src}, extra...)...)
		wantExit(t, code, out, false)
		wantText(t, out, "setup changed nothing", "dispatcher")
		e.nothingChanged(t)
	}
}

func TestSetupRefusesAProjectScopeEnable(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.mustRunSetup(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRunSetup(t, "enable", "vsdd-factory", "--scope", "project")
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "scope project", "sideshow disable vsdd-factory")
}

func TestSetupRefusesALibrarySource(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]map[string]string{
		"company.toml only": {"company.toml": "name = \"vsdd-factory\"\nversion = \"" + rc1 + "\"\n"},
		"two versions": {
			"company.toml": "name = \"vsdd-factory\"\nversion = \"" + rc2 + "\"\n",
			"pack.yaml":    "name: vsdd-factory\nversion: " + rc1 + "\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSetupEnv(t)
			e.lock(t, lockFor(rc1, false, ""))
			src := filepath.Join(t.TempDir(), "lib")
			for f, body := range files {
				writeSetupFile(t, filepath.Join(src, f), body, 0o644)
			}
			out, code := e.run(t, "setup", "--from", "vsdd-factory="+src)
			wantExit(t, code, out, false)
			wantText(t, out, "setup does not install libraries")
			e.nothingChanged(t)
		})
	}
}

// outside is a folder beyond the store and the repo, holding one file.
func outside(t *testing.T, rel string) (dir, file string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "elsewhere")
	file = filepath.Join(dir, rel)
	writeSetupFile(t, file, "keep\n", 0o644)
	return dir, file
}

func wantOnly(t *testing.T, dir, file string) {
	t.Helper()
	var files []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 1 || files[0] != file {
		t.Errorf("folder outside the store changed: %v, want only %s", files, file)
	}
}

func TestSetupWritesStoreVersionsOnlyInsideTheStore(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, false, ""))
	dir, file := outside(t, "keep.txt")
	if err := os.Symlink(dir, filepath.Join(e.data, "packs")); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "outside the store")
	wantOnly(t, dir, file)
}

func TestSetupReplacesRenderedCopiesOnlyInsideTheStore(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.mustRunSetup(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	dir, file := outside(t, filepath.Join("vsdd-factory", rc1, "keep.txt"))
	if err := os.Symlink(dir, filepath.Join(e.data, "bound")); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "outside the store")
	wantOnly(t, dir, file)
}

func TestSetupAcceptsAStoreRootThatIsALink(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	link := e.data + "-link"
	if err := os.Symlink(e.data, link); err != nil {
		t.Fatal(err)
	}
	e.data = link
	e.mustRunSetup(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
}

func TestSetupNeedsLocalSettingsToBeTheirOwnFile(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	committed := filepath.Join(e.repo, ".claude", "settings.json")
	writeSetupFile(t, committed, "{}\n", 0o644)
	if err := os.Symlink("settings.json", filepath.Join(e.repo, ".claude", "settings.local.json")); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "settings.local.json", "its own file")
	if data, err := os.ReadFile(committed); err != nil || string(data) != "{}\n" {
		t.Errorf("committed settings changed: %q %v", data, err)
	}
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

func TestSetupRefusesAnOversizedLock(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, "")+"#"+strings.Repeat("x", 2<<20)+"\n")
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "too large")
}

func TestSetupRefusesADamagedRegistryBeforeWriting(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	writeSetupFile(t, filepath.Join(e.data, "registry.yaml"), "\x00{{{", 0o644)
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "setup changed nothing", "parse registry")
	if e.installed(rc1) {
		t.Errorf("a refused setup left the version in the store")
	}
}

func TestSetupRefusesATruncatedPluginManifest(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	src := pluginSource(t, rc1)
	writeSetupFile(t, filepath.Join(src, ".claude-plugin", "plugin.json"), `{"name": "vsdd-fac`, 0o644)
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, false)
	wantText(t, out, "plugin.json")
	if e.installed(rc1) {
		t.Errorf("a refused setup left the version in the store")
	}
}

func TestSetupRefusesAnotherPluginRootBeforeWriting(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	writeSetupFile(t, filepath.Join(e.repo, ".claude", "settings.local.json"), `{"env":{"CLAUDE_PLUGIN_ROOT":"/elsewhere"}}`, 0o644)
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "setup changed nothing", "CLAUDE_PLUGIN_ROOT")
	if e.installed(rc1) {
		t.Errorf("a refused setup left the version in the store")
	}
}

func TestSetupRefusesTwoPacksThatAskForActivation(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, "")+"\n[packs.other]\nversion = \"1.0.0\"\nactivation_required = true\n")
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "only one pack", "other", "vsdd-factory")
	if e.installed(rc1) {
		t.Errorf("a refused setup left the version in the store")
	}
}

func TestSetupNamesADanglingLockLink(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	if err := os.Symlink("nowhere", filepath.Join(e.repo, "sideshow.lock")); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "link")
}

func TestSetupRefusesLocalSettingsThatGitTracks(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	writeSetupFile(t, filepath.Join(e.repo, ".claude", "settings.local.json"), "{}\n", 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", ".claude/settings.local.json"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = e.repo
		cmd.Env = []string{"HOME=" + e.home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "tracked by git")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

func TestActivateNeedsLocalSettingsToBeTheirOwnFile(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.mustRunSetup(t, "install", "vsdd-factory", "--from", pluginSource(t, rc1), "--no-permissions")
	e.mustRunSetup(t, "enable", "vsdd-factory")
	local := filepath.Join(e.repo, ".claude", "settings.local.json")
	committed := filepath.Join(e.repo, ".claude", "settings.json")
	if err := os.Rename(local, committed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("settings.json", local); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(committed)
	if err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "activate", "vsdd-factory", "--agent", "vsdd-factory-github-ops")
	wantExit(t, code, out, false)
	wantText(t, out, "its own file")
	if after, err := os.ReadFile(committed); err != nil || string(after) != string(before) {
		t.Errorf("committed settings changed: %s %v", after, err)
	}
}

// trackedLocalSettings commits nothing; it stages the local settings, which is
// enough for git to track them.
func (e setupEnv) trackedLocalSettings(t *testing.T) {
	t.Helper()
	writeSetupFile(t, filepath.Join(e.repo, ".claude", "settings.local.json"), "{}\n", 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", ".claude/settings.local.json"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = e.repo
		cmd.Env = []string{"HOME=" + e.home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestSetupRefusesTrackedLocalSettingsMissingFromTheWorktree(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.trackedLocalSettings(t)
	if err := os.Rename(filepath.Join(e.repo, ".claude"), filepath.Join(t.TempDir(), "claude")); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "tracked by git")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

func TestSetupRefusesWhenGitCannotSayWhatItTracks(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.trackedLocalSettings(t)
	writeSetupFile(t, filepath.Join(e.repo, ".git", "index"), "not an index\n", 0o644)
	out, code := e.run(t, "setup", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "cannot tell whether git tracks")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

// An install stopped after the copy is refused by setup, and the command setup
// prints brings the clone to a finished one.
func TestSetupRecoversAnInstallStoppedAtTheRegistry(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	src := pluginSource(t, rc1)
	registry := filepath.Join(e.data, "registry.yaml")
	if err := os.Symlink(filepath.Join(e.data, "missing", "registry.yaml"), registry); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "install", "vsdd-factory", "--from", src, "--no-permissions")
	wantExit(t, code, out, false)
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	out, code = e.run(t, "setup")
	wantExit(t, code, out, false)
	wantText(t, out, "did not finish", "sideshow install vsdd-factory --from")

	e.mustRunSetup(t, "install", "vsdd-factory", "--from", src, "--force", "--no-permissions")
	e.mustRunSetup(t, "setup")
	out, code = e.run(t, "list")
	wantExit(t, code, out, true)
	wantText(t, out, "vsdd-factory", rc1)
}

// A checkout without git on PATH may still track the file, so it is refused.
func TestSetupRefusesACheckoutWhenGitIsNotInstalled(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.trackedLocalSettings(t)
	src := pluginSource(t, rc1)
	cmd := exec.Command(e.bin, "setup", "--from", "vsdd-factory="+src)
	cmd.Dir = e.repo
	cmd.Env = []string{
		"HOME=" + e.home,
		"SIDESHOW_HOME=" + e.data,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(e.home, ".claude"),
		"PATH=" + t.TempDir(),
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("setup succeeded, want a refusal")
	}
	wantText(t, string(out), "cannot tell whether git tracks")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

// Only an exit of 0 is an answer from git about what it tracks.
func TestSetupRefusesWhenGitExitsOne(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	e.trackedLocalSettings(t)
	src := pluginSource(t, rc1)
	stub := t.TempDir()
	writeSetupFile(t, filepath.Join(stub, "git"), "#!/bin/sh\nexit 1\n", 0o755)
	cmd := exec.Command(e.bin, "setup", "--from", "vsdd-factory="+src)
	cmd.Dir = e.repo
	cmd.Env = []string{
		"HOME=" + e.home,
		"SIDESHOW_HOME=" + e.data,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(e.home, ".claude"),
		"PATH=" + stub,
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("setup succeeded, want a refusal")
	}
	wantText(t, string(out), "cannot tell whether git tracks")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}

func TestSetupRefusesTrackedSettingsThroughALinkToASubfolder(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	root := e.repo
	project := filepath.Join(root, "project")
	writeSetupFile(t, filepath.Join(project, "sideshow.lock"), lockFor(rc1, true, ""), 0o644)
	writeSetupFile(t, filepath.Join(project, ".claude", "settings.local.json"), "{}\n", 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", "project/.claude/settings.local.json"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + e.home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.Rename(filepath.Join(project, ".claude"), filepath.Join(t.TempDir(), "claude")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "setup", "--repo", link, "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, false)
	wantText(t, out, "tracked by git")
	if e.installed(rc1) {
		t.Errorf("a refused setup installed the pack")
	}
}
