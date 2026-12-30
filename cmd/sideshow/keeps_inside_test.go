//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/pack"
)

// linkedGitignore is a bound-pack repo whose .gitignore is a link to a file
// outside it.
func linkedGitignore(t *testing.T) (repo, shared string) {
	t.Helper()
	repo = identityFixture(t, "bmad", "widget")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shared = filepath.Join(dir, "shared-ignore")
	if err := os.WriteFile(shared, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(repo, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	return repo, shared
}

func projectInit(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return captureStdout(t, func() error {
		return runProjectInitForPack(append([]string{"bmad", "--user-name", "Ada"}, args...))
	})
}

func content(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestKeepsInside_Identity(t *testing.T) {
	path, save := scene(t)
	target := filepath.Join(t.TempDir(), "shared.toml")
	if err := os.WriteFile(target, []byte("[other]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := save(); err == nil || !strings.Contains(err.Error(), "outside the repo") {
		t.Errorf("seed through a link to outside: %v", err)
	}
	if got := content(target); got != "[other]\n" {
		t.Errorf("the file outside the repo changed: %q", got)
	}
}

func TestKeepsInside_ProjectDirs(t *testing.T) {
	repo := identityFixture(t, "bmad", "widget")
	target := filepath.Join(t.TempDir(), "gone")
	if err := os.Symlink(target, filepath.Join(repo, "_bmad-output")); err != nil {
		t.Fatal(err)
	}
	if _, err := projectInit(t); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("project init: %v, want a refusal", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("a folder was created at the link's end: %v", err)
	}
}

func TestKeepsInside_ProjectIdentity(t *testing.T) {
	repo := identityFixture(t, "bmad", "widget")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "repos.yaml"), []byte("repos: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".sideshow")); err != nil {
		t.Fatal(err)
	}
	_, err := captureStdout(t, func() error { return runInit([]string{"--scope", "project"}) })
	if err == nil || !strings.Contains(err.Error(), "outside the repo") {
		t.Errorf("init --scope project: %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("something was created outside the repo: %v", entries)
	}
}

func TestCLI_AllowOutside(t *testing.T) {
	_, shared := linkedGitignore(t)
	if _, err := projectInit(t); err == nil {
		t.Error("without the flag: no refusal")
	}
	if got := content(shared); got != "mine\n" {
		t.Errorf("without the flag the file changed: %q", got)
	}
	if _, err := projectInit(t, "--allow-outside", shared); err != nil {
		t.Errorf("with the flag: %v", err)
	}
	if got := content(shared); !strings.Contains(got, "/_bmad/") {
		t.Errorf("with the flag the line was not written: %q", got)
	}
}

func TestCLI_RefusalExitAndRest(t *testing.T) {
	repo, shared := linkedGitignore(t)
	if _, err := projectInit(t); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("project init: %v, want an error so the run exits 1", err)
	}
	if got := content(shared); got != "mine\n" {
		t.Errorf("the file outside the repo changed: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(repo, "_bmad", "custom")); err != nil {
		t.Errorf("the other artifacts were not written: %v", err)
	}
}

func TestCLI_DryRunRefusal(t *testing.T) {
	_, _ = linkedGitignore(t)
	out, err := projectInit(t, "--dry-run")
	if err == nil {
		t.Error("dry run: no error for a write that would be refused")
	}
	if !strings.Contains(out, "would refuse") {
		t.Errorf("dry run output lacks the refusal:\n%s", out)
	}
}

func TestCLI_EmptyAllowOutside(t *testing.T) {
	identityFixture(t, "bmad", "widget")
	if _, err := projectInit(t, "--allow-outside", ""); err == nil || !strings.Contains(err.Error(), "--allow-outside") {
		t.Errorf("empty value: %v, want it refused", err)
	}
}

func TestCLI_InitAllowOutside(t *testing.T) {
	identityFixture(t, "bmad", "widget")
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"pack.yaml": "name: bmad\nversion: 2.0.0\n", "core/config.yaml": "user_name: x\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := pack.InstallFromLocal("bmad", src, true); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	repo := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, "_bmad")); err != nil {
		t.Fatal(err)
	}
	written := filepath.Join(outside, "core", "config.yaml")
	run := func(args ...string) error {
		_, err := captureStdout(t, func() error { return runInit(append([]string{"--project", repo}, args...)) })
		return err
	}
	if err := run(); err == nil {
		t.Error("without the flag: no refusal")
	}
	if _, err := os.Lstat(written); !os.IsNotExist(err) {
		t.Errorf("without the flag a config was written outside: %v", err)
	}
	if err := run("--allow-outside", outside); err != nil {
		t.Errorf("with the flag: %v", err)
	}
	if content(written) == "" {
		t.Error("with the flag no config was written")
	}
}
