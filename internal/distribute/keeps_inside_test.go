//go:build unix

package distribute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linkOut makes repo/at a symlink to target.
func linkOut(t *testing.T, repo, at, target string) {
	t.Helper()
	p := filepath.Join(repo, at)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, a Action) {
	t.Helper()
	if a.Status != "error" || !strings.Contains(a.Detail, "outside the repo") {
		t.Errorf("status %q detail %q, want a refusal", a.Status, a.Detail)
	}
}

func empty(t *testing.T, dir string) {
	t.Helper()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("something was created outside the repo: %v", entries)
	}
}

// outsideFile makes a file outside the repo and returns its path and a check
// that its bytes did not change.
func outsideFile(t *testing.T, content string) (string, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shared")
	plant(t, path, content)
	return path, func() {
		t.Helper()
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("the file outside the repo changed: %q", got)
		}
	}
}

func TestKeepsInside_Rules(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, ".claude", outside)
	opts := defaultOpts(packFile(t, "rule.md", "r\n"))
	refused(t, distributeRule(repo, RuleArtifact{Source: "rule.md", Target: ".claude/rules/r.md"}, opts))
	empty(t, outside)
}

func TestKeepsInside_Hook(t *testing.T) {
	repo := t.TempDir()
	path, unchanged := outsideFile(t, "{}\n")
	linkOut(t, repo, ".claude/settings.json", path)
	refused(t, distributeHook(repo, testHook, defaultOpts(t.TempDir())))
	unchanged()
}

func TestKeepsInside_ClaudeMD(t *testing.T) {
	repo := t.TempDir()
	path, unchanged := outsideFile(t, "# Mine\n")
	linkOut(t, repo, "CLAUDE.md", path)
	opts := defaultOpts(packFile(t, "section.md", "body\n"))
	refused(t, distributeClaudeMD(repo, ClaudeMDArtifact{ID: "s1", Source: "section.md"}, opts))
	unchanged()
}

func TestKeepsInside_Gitignore(t *testing.T) {
	repo := t.TempDir()
	path, unchanged := outsideFile(t, "node_modules\n")
	linkOut(t, repo, ".gitignore", path)
	refused(t, distributeGitignore(repo, "/_x/", defaultOpts(t.TempDir())))
	unchanged()
}

func TestKeepsInside_Files(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "conf", outside)
	opts := defaultOpts(packFile(t, "cfg", "new\n"))
	refused(t, distributeFile(repo, FileArtifact{Source: "cfg", Target: "conf/x.cfg"}, opts))
	empty(t, outside)
}

// Same bytes and a receipt, but the wrong mode: the only act is a chmod.
func TestKeepsInside_Chmod(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "conf", outside)
	target := filepath.Join(outside, "x.cfg")
	plant(t, target, "same\n")
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := defaultOpts(packFile(t, "cfg", "same\n"))
	opts.PriorChecksums = map[string]string{"conf/x.cfg": "sha256:" + sha256hex([]byte("same\n"))}
	refused(t, distributeFile(repo, FileArtifact{Source: "cfg", Target: "conf/x.cfg"}, opts))
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("mode outside the repo changed: %v, %v", info, err)
	}
}

func TestKeepsInside_CustomDir(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "cfg", outside)
	bridge := CustomBridgeArtifact{UpstreamPath: "_x/custom", PerRepoDir: "cfg/_x-custom"}
	refused(t, distributeCustomBridge(repo, bridge, defaultOpts(t.TempDir()))[0])
	empty(t, outside)
}

func TestKeepsInside_Symlink(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "links", outside)
	refused(t, distributeSymlink(repo, SymlinkArtifact{Path: "links/a", Target: "../x"}, defaultOpts(t.TempDir())))
	empty(t, outside)
}

func TestKeepsInside_RuntimeLink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SIDESHOW_HOME", home)
	plant(t, filepath.Join(home, "packs", "testpack", "current", "core", "f"), "x\n")
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "_testpack", outside)
	actions := distributeRuntimeLinks(repo, "_testpack", []RuntimeLink{{Link: "core", Target: "core"}}, defaultOpts(t.TempDir()))
	refused(t, actions[0])
	empty(t, outside)
}
