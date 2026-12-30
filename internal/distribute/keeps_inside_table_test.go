//go:build unix

package distribute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writerCase is one writer whose only write would land outside the repo.
type writerCase struct {
	name string
	// setup returns the writer and the path that exists, or has the wanted
	// mode, once the write has happened.
	setup func(t *testing.T, repo, outside string) (run func(Options) Action, written func() bool)
}

func exists(path string) func() bool {
	return func() bool {
		_, err := os.Lstat(path)
		return err == nil
	}
}

func holds(path, want string) func() bool {
	return func() bool {
		b, _ := os.ReadFile(path)
		return strings.Contains(string(b), want)
	}
}

func writerCases() []writerCase {
	return []writerCase{
		{"hook", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			path := filepath.Join(outside, "settings.json")
			plant(t, path, "{}\n")
			linkOut(t, repo, ".claude/settings.json", path)
			return func(o Options) Action { return distributeHook(repo, testHook, o) }, holds(path, "bd prime")
		}},
		{"claude_md", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			path := filepath.Join(outside, "CLAUDE.md")
			plant(t, path, "# Mine\n")
			linkOut(t, repo, "CLAUDE.md", path)
			root := packFile(t, "section.md", "body\n")
			return func(o Options) Action {
				o.PackRoot = root
				return distributeClaudeMD(repo, ClaudeMDArtifact{ID: "s1", Source: "section.md"}, o)
			}, holds(path, "body")
		}},
		{"gitignore", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			path := filepath.Join(outside, "ignore")
			plant(t, path, "node_modules\n")
			linkOut(t, repo, ".gitignore", path)
			return func(o Options) Action { return distributeGitignore(repo, "/_x/", o) }, holds(path, "/_x/")
		}},
		{"rules", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			linkOut(t, repo, ".claude", outside)
			root := packFile(t, "rule.md", "r\n")
			return func(o Options) Action {
				o.PackRoot = root
				return distributeRule(repo, RuleArtifact{Source: "rule.md", Target: ".claude/rules/r.md"}, o)
			}, exists(filepath.Join(outside, "rules", "r.md"))
		}},
		{"files", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			linkOut(t, repo, "conf", outside)
			root := packFile(t, "cfg", "new\n")
			return func(o Options) Action {
				o.PackRoot = root
				return distributeFile(repo, FileArtifact{Source: "cfg", Target: "conf/x.cfg"}, o)
			}, exists(filepath.Join(outside, "x.cfg"))
		}},
		{"chmod only", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			linkOut(t, repo, "conf", outside)
			path := filepath.Join(outside, "x.cfg")
			plant(t, path, "same\n")
			if err := os.Chmod(path, 0o755); err != nil {
				t.Fatal(err)
			}
			root := packFile(t, "cfg", "same\n")
			return func(o Options) Action {
					o.PackRoot = root
					o.PriorChecksums = map[string]string{"conf/x.cfg": "sha256:" + sha256hex([]byte("same\n"))}
					return distributeFile(repo, FileArtifact{Source: "cfg", Target: "conf/x.cfg"}, o)
				}, func() bool {
					info, err := os.Stat(path)
					return err == nil && info.Mode().Perm()&0o100 == 0
				}
		}},
		{"custom dir", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			linkOut(t, repo, "cfg", outside)
			bridge := CustomBridgeArtifact{UpstreamPath: "_x/custom", PerRepoDir: "cfg/_x-custom"}
			return func(o Options) Action { return distributeCustomBridge(repo, bridge, o)[0] },
				exists(filepath.Join(outside, "_x-custom"))
		}},
		{"symlink", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			linkOut(t, repo, "links", outside)
			return func(o Options) Action {
				return distributeSymlink(repo, SymlinkArtifact{Path: "links/a", Target: "../x"}, o)
			}, exists(filepath.Join(outside, "a"))
		}},
		{"runtime link", func(t *testing.T, repo, outside string) (func(Options) Action, func() bool) {
			home := t.TempDir()
			t.Setenv("SIDESHOW_HOME", home)
			plant(t, filepath.Join(home, "packs", "testpack", "current", "core", "f"), "x\n")
			linkOut(t, repo, "_testpack", outside)
			return func(o Options) Action {
				return distributeRuntimeLinks(repo, "_testpack", []RuntimeLink{{Link: "core", Target: "core"}}, o)[0]
			}, exists(filepath.Join(outside, "core"))
		}},
	}
}

func TestKeepsInside_DryRun(t *testing.T) {
	for _, c := range writerCases() {
		t.Run(c.name, func(t *testing.T) {
			run, written := c.setup(t, t.TempDir(), t.TempDir())
			opts := defaultOpts(t.TempDir())
			opts.DryRun = true
			if a := run(opts); a.Status != "error" || !strings.Contains(a.Detail, "would refuse") {
				t.Errorf("status %q detail %q, want a dry-run refusal", a.Status, a.Detail)
			}
			if written() {
				t.Error("the dry run wrote outside the repo")
			}
		})
	}
}

// Each writer refuses, then writes once the folder outside is named.
func TestKeepsInside_AllowedForEveryWriter(t *testing.T) {
	for _, c := range writerCases() {
		t.Run(c.name, func(t *testing.T) {
			outside := t.TempDir()
			run, written := c.setup(t, t.TempDir(), outside)
			opts := defaultOpts(t.TempDir())
			refused(t, run(opts))
			if written() {
				t.Fatal("written without the path being named")
			}
			opts.AllowOutside = []string{outside}
			if a := run(opts); a.Status == "error" || !written() {
				t.Errorf("status %q detail %q, want the write", a.Status, a.Detail)
			}
		})
	}
}

// The path a refusal prints for a file that does not exist yet is accepted
// as it stands.
func TestKeepsInside_PrintedPathWorks(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, ".claude", outside)
	opts := defaultOpts(packFile(t, "rule.md", "r\n"))
	rule := RuleArtifact{Source: "rule.md", Target: ".claude/rules/r.md"}
	a := distributeRule(repo, rule, opts)
	_, printed, ok := strings.Cut(a.Detail, "--allow-outside ")
	if !ok {
		t.Fatalf("the refusal prints no path: %q", a.Detail)
	}
	opts.AllowOutside = []string{printed}
	if a := distributeRule(repo, rule, opts); a.Status != "wrote" {
		t.Errorf("status %q detail %q, want the write", a.Status, a.Detail)
	}
}

// A refusal does not lose the record that lets a later run update the file.
func TestKeepsInside_RefusalKeepsReceipt(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	linkOut(t, repo, "conf", outside)
	plant(t, filepath.Join(outside, "x.cfg"), "old\n")
	receipt := "sha256:" + sha256hex([]byte("old\n"))
	opts := defaultOpts(packFile(t, "cfg", "new\n"))
	opts.PriorChecksums = map[string]string{"conf/x.cfg": receipt}
	a := distributeFile(repo, FileArtifact{Source: "cfg", Target: "conf/x.cfg"}, opts)
	refused(t, a)
	if !a.RecordReceipt || a.Artifact.Checksum != receipt {
		t.Errorf("record %v checksum %q, want the earlier receipt kept", a.RecordReceipt, a.Artifact.Checksum)
	}
}

// Nothing to write is not a refusal, wherever the file is.
func TestKeepsInside_NothingToWriteIsSkipped(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	opts := defaultOpts(packFile(t, "section.md", "body\n"))
	ignore := filepath.Join(outside, "ignore")
	plant(t, ignore, "/_x/\n")
	linkOut(t, repo, ".gitignore", ignore)
	settings := filepath.Join(outside, "settings.json")
	plant(t, settings, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"bd prime"}]}]}}`)
	linkOut(t, repo, ".claude/settings.json", settings)
	md := filepath.Join(outside, "CLAUDE.md")
	plant(t, md, sectionBegin("s1")+"\nbody\n\n"+sectionEnd("s1")+"\n")
	linkOut(t, repo, "CLAUDE.md", md)
	linkOut(t, repo, "links", outside)
	if err := os.Symlink("../x", filepath.Join(outside, "a")); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]Action{
		"gitignore": distributeGitignore(repo, "/_x/", opts),
		"hook":      distributeHook(repo, testHook, opts),
		"claude_md": distributeClaudeMD(repo, ClaudeMDArtifact{ID: "s1", Source: "section.md"}, opts),
		"symlink":   distributeSymlink(repo, SymlinkArtifact{Path: "links/a", Target: "../x"}, opts),
	} {
		if a.Status != "skipped" {
			t.Errorf("%s: status %q detail %q, want skipped", name, a.Status, a.Detail)
		}
	}
}
