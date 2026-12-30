package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/repopath"
)

func TestInstallScopeProjectRefusesLinkedSettings(t *testing.T) {
	sideshowHome(t)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "pack.yaml"), []byte("name: demo\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), "settings.local.json")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".claude", "settings.local.json")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)

	args := []string{"demo", "--from", src, "--scope", "project", "--yes"}
	err := runInstall(args)
	var refusal *repopath.OutsideError
	if !errors.As(err, &refusal) {
		t.Fatalf("err = %v, want a refusal of a write outside the project", err)
	}
	if !strings.Contains(err.Error(), "demo is installed") {
		t.Errorf("refusal does not say the pack is installed: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "{}\n" {
		t.Errorf("file outside the project changed: %s", got)
	}

	if err := runInstall(append(args, "--force", "--allow-outside", outside)); err != nil {
		t.Fatalf("install with the file allowed: %v", err)
	}
	if got, _ := os.ReadFile(outside); !strings.Contains(string(got), "Read(") {
		t.Errorf("permission not written with the file allowed: %s", got)
	}
}

func TestProjectWriteCommandsTakeAllowOutside(t *testing.T) {
	sideshowHome(t)
	args := []string{"demo", "--allow-outside", "/a", "--allow-outside=/b"}
	want := "/a,/b"

	for name, parse := range map[string]func([]string) ([]string, error){
		"enable": func(a []string) ([]string, error) {
			o, err := parseEnableArgs(a)
			if err != nil {
				return nil, err
			}
			return o.AllowOutside, nil
		},
		"disable": func(a []string) ([]string, error) {
			o, err := parseDisableArgs(a)
			if err != nil {
				return nil, err
			}
			return o.AllowOutside, nil
		},
		"activate": func(a []string) ([]string, error) {
			o, _, err := parseActivate(a)
			if err != nil {
				return nil, err
			}
			return o.AllowOutside, nil
		},
		"deactivate": func(a []string) ([]string, error) {
			o, _, err := parseDeactivate(a)
			if err != nil {
				return nil, err
			}
			return o.AllowOutside, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parse(args)
			if err != nil || strings.Join(got, ",") != want {
				t.Errorf("parse: AllowOutside = %v, err = %v; want %s", got, err, want)
			}
		})
	}
	t.Run("adopt", func(t *testing.T) {
		got, err := parseAdoptArgs(args)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if a, m := strings.Join(got.opts.AllowOutside, ","), strings.Join(got.mig.AllowOutside, ","); a != want || m != want {
			t.Errorf("AllowOutside = %q for adopt and %q for migrate, want %q for both", a, m, want)
		}
	})
}

func TestInstallScopeProjectRefusesASettingsLinkThatPointsAtNothing(t *testing.T) {
	sideshowHome(t)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "pack.yaml"), []byte("name: demo\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	target := filepath.Join(t.TempDir(), "absent.json")
	if err := os.Mkdir(filepath.Join(project, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(project, ".claude", "settings.local.json")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)

	err := runInstall([]string{"demo", "--from", src, "--scope", "project", "--yes"})
	var missing *repopath.MissingTargetError
	if !errors.As(err, &missing) {
		t.Errorf("err = %v, want a refusal of a link that points at nothing", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("the missing target was created (lstat: %v)", err)
	}
}

// sideshowHome points SIDESHOW_HOME at a scratch folder. An installed pack is
// read-only, so write permission is put back before the folder is removed.
func sideshowHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SIDESHOW_HOME", home)
	t.Cleanup(func() {
		_ = filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
}
