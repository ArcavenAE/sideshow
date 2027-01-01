package bindings

import (
	"path/filepath"
	"testing"
)

// A synced copy that matches its source but holds protected state is kept by
// uninstall.
func TestPlanPackRemovalKeepsACopyHoldingProtectedState(t *testing.T) {
	e := newStaleEnv(t)
	project := t.TempDir()
	source := filepath.Join(project, "_demo-custom", "skills", "mine")
	mustWrite(t, filepath.Join(source, "SKILL.md"))
	mustWrite(t, filepath.Join(source, ".factory", "state"))
	if _, err := RegisterCustomSource(project, "demo"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSync([]Binding{NewCustomSkillDirBinding("demo", project, []string{"mine"})}); err != nil {
		t.Fatal(err)
	}
	removal, err := PlanPackRemoval("demo", []string{"1.0.0"}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer removal.Close()
	synced := filepath.Join(e.config, "skills", "mine")
	if len(removal.Remove) != 0 || len(removal.Keep) != 1 || removal.Keep[0].Path != synced {
		t.Errorf("remove = %v, keep = %v; want only %s kept", removal.Remove, removal.Keep, synced)
	}
}
