package bindings

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestBoundInventoryMatchesWhatIsRendered(t *testing.T) {
	store := t.TempDir()
	for _, rel := range []string{"skills/jira/SKILL.md", "skills/activate/SKILL.md", "agents/reviewer.md", "agents/orchestrator/planner.md"} {
		path := filepath.Join(store, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	inv := &PluginInventory{
		SkillDirs:      []string{"skills/jira"},
		ExcludedSkills: []string{"skills/activate"},
		AgentFiles:     []string{"agents/reviewer.md", "agents/orchestrator/planner.md"},
	}
	dest := filepath.Join(t.TempDir(), "bound")
	if _, err := RenderBoundVariant(store, inv, "vsdd-factory", "vsdd", dest); err != nil {
		t.Fatal(err)
	}
	var written []string
	err := filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dest, path)
		written = append(written, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := BoundInventory(inv, "vsdd-factory", "vsdd")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, s := range got.SkillDirs {
		want = append(want, s+"/SKILL.md")
	}
	want = append(want, got.AgentFiles...)
	sort.Strings(want)
	sort.Strings(written)
	if !reflect.DeepEqual(want, written) {
		t.Errorf("inventory names %v, rendered %v", want, written)
	}
}
