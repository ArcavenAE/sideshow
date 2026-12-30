//go:build unix

package weave

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A shim target that is a link pointing at nothing is refused.
func TestKeepsInside_Shim(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "gone.md")
	if err := os.MkdirAll(filepath.Join(root, ".claude", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, ".claude", "commands", "a.md")); err != nil {
		t.Fatal(err)
	}
	d := loadFrom(t, `schema_version: 0.1.0
pack: bmad
slash_commands:
  - id: a
    target: .claude/commands/a.md
    body: "hi"
`)
	res, err := Apply(d, root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if a := res.Actions[0]; a.Outcome != Failed || !strings.Contains(a.Detail, "points at nothing") {
		t.Errorf("outcome %v (%s), want a refusal", a.Outcome, a.Detail)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("a file was created at the link's end: %v", err)
	}
}
