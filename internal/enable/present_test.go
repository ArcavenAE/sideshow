package enable

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/ledger"
)

func TestMissingFromRepoTellsPackNamesApart(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	settings := filepath.Join(repo, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"hooks":{"PreToolUse":[{"_managed_by":"sideshow:a-b"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	missing, err := MissingFromRepo(repo, "a", ledger.Row{SettingsScope: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) == 0 {
		t.Errorf("pack a reads as present on pack a-b's hook entries")
	}
}
