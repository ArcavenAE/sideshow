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
	wantText(t, out, "did not finish", "--from vsdd-factory=")
	if e.ledger(t) != "" {
		t.Errorf("a partial store copy was enabled")
	}

	out, code = e.run(t, "setup", "--from", "vsdd-factory="+src)
	wantExit(t, code, out, true)
	skill := filepath.Join(e.data, "packs", "vsdd-factory", rc1, "skills", "jira", "SKILL.md")
	if _, err := os.Stat(skill); err != nil {
		t.Errorf("re-running with --from did not complete the copy: %v", err)
	}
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

func TestSetupDryRunSaysEnableChecksComeLater(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.lock(t, lockFor(rc1, true, ""))
	out, code := e.run(t, "setup", "--dry-run", "--from", "vsdd-factory="+pluginSource(t, rc1))
	wantExit(t, code, out, true)
	wantText(t, out, "enable runs its own checks only when it is done")
}
