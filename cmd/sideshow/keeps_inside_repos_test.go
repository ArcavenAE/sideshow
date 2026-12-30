//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// orchRig is a project with two repos in repos.yaml: "named", whose path the
// test chooses, and "ok", a plain folder inside the project.
type orchRig struct {
	*rcptRig
	base, orch string
}

func newOrchRig(t *testing.T, namedPath string) *orchRig {
	t.Helper()
	r := newRcptRig(t)
	o := &orchRig{rcptRig: r, base: filepath.Dir(r.repo)}
	o.orch = filepath.Join(o.base, "orch")
	o.mkdir("orch/ok")
	yml := "repos:\n  named:\n    path: " + namedPath + "\n    type: service\n  ok:\n    path: ok\n    type: service\n"
	if err := os.WriteFile(filepath.Join(o.orch, "repos.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	r.install("0.1.0")
	return o
}

func (o *orchRig) mkdir(rel string) string {
	o.t.Helper()
	p := filepath.Join(o.base, rel)
	if err := os.MkdirAll(p, 0o755); err != nil {
		o.t.Fatal(err)
	}
	return p
}

func (o *orchRig) symlink(target, rel string) {
	o.t.Helper()
	if err := os.Symlink(target, filepath.Join(o.base, rel)); err != nil {
		o.t.Fatal(err)
	}
}

func (o *orchRig) run(root string, args ...string) (string, error) {
	o.t.Helper()
	return captureStdout(o.t, func() error {
		return runInit(append([]string{"--scope", "project", "--project", root, "--pack", rcptPack}, args...))
	})
}

// outsideRepos are the two ways a repo folder can land outside the project.
// Each returns the rig and the folder outside.
func outsideRepos() map[string]func(*testing.T) (*orchRig, string) {
	return map[string]func(*testing.T) (*orchRig, string){
		"path": func(t *testing.T) (*orchRig, string) {
			o := newOrchRig(t, "../elsewhere")
			return o, o.mkdir("elsewhere")
		},
		"link": func(t *testing.T) (*orchRig, string) {
			o := newOrchRig(t, "named")
			out := o.mkdir("elsewhere")
			o.symlink(out, "orch/named")
			return o, out
		},
	}
}

func TestKeepsInside_RepoFolder(t *testing.T) {
	for name, setup := range outsideRepos() {
		t.Run(name, func(t *testing.T) {
			o, outside := setup(t)
			out, err := o.run(o.orch)
			if err == nil || !strings.Contains(err.Error(), "refused") {
				t.Errorf("err = %v, want a refusal so the run exits 1", err)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Errorf("written outside the project: %v", entries)
			}
			if !strings.Contains(out, "--allow-outside "+outside) {
				t.Errorf("the path to pass is not printed:\n%s", out)
			}
			if strings.Contains(out, "1 not cloned") {
				t.Errorf("a refused repo was counted as not cloned:\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(o.orch, "ok", rcptFile)); err != nil {
				t.Errorf("the other repo was not written: %v", err)
			}
		})
	}
}

func TestKeepsInside_RepoFolderAllowed(t *testing.T) {
	for name, setup := range outsideRepos() {
		t.Run(name, func(t *testing.T) {
			o, outside := setup(t)
			if _, err := o.run(o.orch); err == nil {
				t.Error("without the flag: no refusal")
			}
			// The folder above it allows it too.
			for _, allowed := range []string{outside, o.base} {
				if out, err := o.run(o.orch, "--allow-outside", allowed); err != nil {
					t.Errorf("--allow-outside %s: %v\n%s", allowed, err, out)
				}
			}
			if _, err := os.Stat(filepath.Join(outside, rcptFile)); err != nil {
				t.Errorf("not written with the flag: %v", err)
			}
		})
	}
}

func TestKeepsInside_RepoFolderDryRun(t *testing.T) {
	for name, setup := range outsideRepos() {
		t.Run(name, func(t *testing.T) {
			o, outside := setup(t)
			out, err := o.run(o.orch, "--dry-run")
			if err == nil {
				t.Error("dry run: no error")
			}
			if !strings.Contains(out, "would refuse") {
				t.Errorf("no refusal in the dry run:\n%s", out)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Errorf("the dry run wrote outside: %v", entries)
			}
		})
	}
}

// A refused repo keeps its receipts, so a later allowed run still knows
// sideshow's own files and updates them.
func TestKeepsInside_RepoFolderKeepsReceipts(t *testing.T) {
	o := newOrchRig(t, "named")
	named := o.mkdir("orch/named")
	if out, err := o.run(o.orch); err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	moved := filepath.Join(o.base, "moved")
	if err := os.Rename(named, moved); err != nil {
		t.Fatal(err)
	}
	o.symlink(moved, "orch/named")
	o.install("0.2.0")
	if _, err := o.run(o.orch); err == nil {
		t.Error("without the flag: no refusal")
	}
	if out, err := o.run(o.orch, "--allow-outside", moved); err != nil {
		t.Fatalf("allowed run: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(moved, rcptFile)); string(b) != "a 0.2.0\n" {
		t.Errorf("the file was not updated: %q", b)
	}
}

// These already hold and must keep holding.
func TestKeepsInside_RepoFolderStillInside(t *testing.T) {
	o := newOrchRig(t, "named")
	o.mkdir("orch/real")
	o.symlink("real", "orch/named")
	o.symlink(o.orch, "alias")
	for _, root := range []string{o.orch, filepath.Join(o.base, "alias")} {
		if out, err := o.run(root); err != nil {
			t.Errorf("project root %s: %v\n%s", root, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(o.orch, "real", rcptFile)); err != nil {
		t.Errorf("not written through the link inside: %v", err)
	}
}

func TestCLI_DryRunProjectWritesNothing(t *testing.T) {
	o := newOrchRig(t, "named")
	o.mkdir("orch/named")
	out, err := o.run(o.orch, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(o.orch, ".sideshow")); !os.IsNotExist(err) {
		t.Errorf("the dry run created .sideshow: %v", err)
	}
	for _, repo := range []string{"named", "ok"} {
		if entries, _ := os.ReadDir(filepath.Join(o.orch, repo)); len(entries) != 0 {
			t.Errorf("the dry run wrote in %s: %v", repo, entries)
		}
	}
	if !strings.Contains(out, "would create .sideshow/project.yaml") {
		t.Errorf("the dry run does not say what it would create:\n%s", out)
	}
}

// A forgotten path must not swallow the next flag and turn a preview into a
// real run.
func TestCLI_AllowOutsideRefusesAFlagAsItsPath(t *testing.T) {
	o := newOrchRig(t, "named")
	o.mkdir("orch/named")
	t.Chdir(o.mkdir("orch/ok"))
	for name, run := range map[string]func() error{
		"init":   func() error { _, err := o.run(o.orch, "--allow-outside", "--dry-run"); return err },
		"init =": func() error { _, err := o.run(o.orch, "--allow-outside=-x", "--dry-run"); return err },
		"project init": func() error {
			_, err := captureStdout(t, func() error {
				return runProjectInitForPack([]string{rcptPack, "--allow-outside", "--dry-run"})
			})
			return err
		},
		"project init =": func() error {
			_, err := captureStdout(t, func() error {
				return runProjectInitForPack([]string{rcptPack, "--allow-outside=-x"})
			})
			return err
		},
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "./-name") {
			t.Errorf("%s: %v, want the value refused", name, err)
		}
	}
	for _, rel := range []string{".sideshow", filepath.Join("named", rcptFile), filepath.Join("ok", rcptFile)} {
		if _, err := os.Lstat(filepath.Join(o.orch, rel)); !os.IsNotExist(err) {
			t.Errorf("%s was written: %v", rel, err)
		}
	}
}

func TestCLI_InitTakesTheEqualsForm(t *testing.T) {
	o := newOrchRig(t, "../elsewhere")
	outside := o.mkdir("elsewhere")
	if out, err := o.run(o.orch, "--allow-outside="+outside); err != nil {
		t.Fatalf("--allow-outside=: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(outside, rcptFile)); err != nil {
		t.Errorf("not written: %v", err)
	}
	if _, err := o.run(o.orch, "--allow-outside="); err == nil {
		t.Error("an empty value was accepted")
	}
}

func TestCLI_RepoFolderPathIsQuoted(t *testing.T) {
	o := newOrchRig(t, "../else where")
	outside := o.mkdir("else where")
	out, err := o.run(o.orch)
	if err == nil || !strings.Contains(out, "--allow-outside '"+outside+"'") {
		t.Errorf("err %v, output lacks the quoted path:\n%s", err, out)
	}
}
