//go:build unix

package repopath

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// dirs returns a repo root and a folder outside it, both as physical paths.
func dirs(t *testing.T) (root, outside string) {
	t.Helper()
	phys := func() string {
		p, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	return phys(), phys()
}

func mkfile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func wantPath(t *testing.T, root, path string, allowed []string, want string) {
	t.Helper()
	got, err := Resolve(root, path, allowed)
	if err != nil || got != want {
		t.Errorf("Resolve(%s) = %q, %v; want %q", path, got, err, want)
	}
}

func wantOutside(t *testing.T, root, path string, allowed []string, resolved string) {
	t.Helper()
	_, err := Resolve(root, path, allowed)
	if err == nil {
		t.Errorf("Resolve(%s) accepted; want a refusal naming %s", path, resolved)
		return
	}
	for _, want := range []string{resolved + ", outside the repo", "--allow-outside " + resolved} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
}

func wantMissing(t *testing.T, root, path string, allowed []string) {
	t.Helper()
	_, err := Resolve(root, path, allowed)
	if err == nil {
		t.Errorf("Resolve(%s) accepted; want a refusal for a link that points at nothing", path)
		return
	}
	msg := err.Error()
	for _, want := range []string{"symlink", "points at nothing", "remove the link"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q lacks %q", msg, want)
		}
	}
	for _, bad := range []string{"outside the repo", "--allow-outside"} {
		if strings.Contains(msg, bad) {
			t.Errorf("refusal %q must not say %q", msg, bad)
		}
	}
}

func TestResolve_Inside(t *testing.T) {
	root, _ := dirs(t)
	mkfile(t, filepath.Join(root, "a", "f"))
	wantPath(t, root, filepath.Join(root, "a", "f"), nil, filepath.Join(root, "a", "f"))
	wantPath(t, root, filepath.Join(root, "new", "deep", "f"), nil, filepath.Join(root, "new", "deep", "f"))
}

func TestResolve_LinkStaysInside(t *testing.T) {
	root, _ := dirs(t)
	mkfile(t, filepath.Join(root, "real", "f"))
	link(t, filepath.Join(root, "real", "f"), filepath.Join(root, "alias"))
	link(t, "real", filepath.Join(root, "folder"))
	wantPath(t, root, filepath.Join(root, "alias"), nil, filepath.Join(root, "real", "f"))
	wantPath(t, root, filepath.Join(root, "folder", "new"), nil, filepath.Join(root, "real", "new"))
}

func TestResolve_LinkedParent(t *testing.T) {
	root, outside := dirs(t)
	link(t, outside, filepath.Join(root, ".claude"))
	wantOutside(t, root, filepath.Join(root, ".claude", "rules", "r.md"), nil, filepath.Join(outside, "rules", "r.md"))
}

func TestResolve_LinkedFile(t *testing.T) {
	root, outside := dirs(t)
	mkfile(t, filepath.Join(outside, "f"))
	link(t, filepath.Join(outside, "f"), filepath.Join(root, "f"))
	wantOutside(t, root, filepath.Join(root, "f"), nil, filepath.Join(outside, "f"))
}

func TestResolve_MissingTarget(t *testing.T) {
	root, outside := dirs(t)
	link(t, filepath.Join(outside, "gone"), filepath.Join(root, "out"))
	link(t, filepath.Join(root, "gone"), filepath.Join(root, "in"))
	wantMissing(t, root, filepath.Join(root, "out"), nil)
	wantMissing(t, root, filepath.Join(root, "in"), nil)
}

func TestResolve_MissingTargetUnderLinkedParent(t *testing.T) {
	root, outside := dirs(t)
	link(t, filepath.Join(outside, "gone"), filepath.Join(root, ".claude"))
	wantMissing(t, root, filepath.Join(root, ".claude", "rules", "r.md"), nil)
}

func TestResolve_Allowed(t *testing.T) {
	root, outside := dirs(t)
	file := filepath.Join(outside, "dot", "f")
	mkfile(t, file)
	mkfile(t, filepath.Join(outside, "dot-other", "f"))
	link(t, file, filepath.Join(root, "f"))
	link(t, filepath.Join(outside, "dot-other"), filepath.Join(root, "other"))
	alias := filepath.Join(t.TempDir(), "alias")
	link(t, filepath.Join(outside, "dot"), alias)
	t.Chdir(outside)

	in := filepath.Join(root, "f")
	// The file itself, its folder, a link to the folder, a relative path.
	for _, allowed := range []string{file, filepath.Join(outside, "dot"), alias, filepath.Join("dot", "f")} {
		wantPath(t, root, in, []string{allowed}, file)
	}
	// A folder whose name only starts the same way allows nothing.
	wantOutside(t, root, filepath.Join(root, "other", "f"), []string{filepath.Join(outside, "dot")},
		filepath.Join(outside, "dot-other", "f"))
}

func TestResolve_AllowedFolderWithMissingTarget(t *testing.T) {
	root, outside := dirs(t)
	link(t, filepath.Join(outside, "gone"), filepath.Join(root, "f"))
	wantMissing(t, root, filepath.Join(root, "f"), []string{outside})
}

func TestResolve_EmptyAllowedValueAllowsNothing(t *testing.T) {
	root, outside := dirs(t)
	mkfile(t, filepath.Join(outside, "f"))
	link(t, filepath.Join(outside, "f"), filepath.Join(root, "f"))
	t.Chdir(outside)
	wantOutside(t, root, filepath.Join(root, "f"), []string{""}, filepath.Join(outside, "f"))
}

// A root reached through a link is the same repo.
func TestResolve_RootThroughALink(t *testing.T) {
	root, _ := dirs(t)
	mkfile(t, filepath.Join(root, "f"))
	alias := filepath.Join(t.TempDir(), "repo")
	link(t, root, alias)
	wantPath(t, alias, filepath.Join(alias, "f"), nil, filepath.Join(root, "f"))
	wantPath(t, alias, filepath.Join(alias, "new", "f"), nil, filepath.Join(root, "new", "f"))
}

// The path after "To allow:" can be pasted into a POSIX shell.
func TestResolve_PrintedPathPastesIntoAShell(t *testing.T) {
	for _, name := range []string{"with space", "it's", "a$b;c"} {
		root, outside := dirs(t)
		target := filepath.Join(outside, name, "f")
		mkfile(t, target)
		link(t, target, filepath.Join(root, "f"))
		_, err := Resolve(root, filepath.Join(root, "f"), nil)
		if err == nil {
			t.Fatalf("%q: accepted", name)
		}
		_, printed, _ := strings.Cut(err.Error(), "--allow-outside ")
		got, serr := exec.Command("/bin/sh", "-c", "printf %s "+printed).Output()
		if serr != nil || string(got) != target {
			t.Errorf("%q: the shell reads %q (%v), want %q", printed, got, serr, target)
		}
	}
}
