package permissions

import (
	"os"
	"path/filepath"
	"testing"
)

// A cut lands in the folder that was opened.
func TestSettingsFileCutsInTheOpenedFolder(t *testing.T) {
	t.Parallel()
	const before = `{"permissions":{"allow":["Read(//store/packs/)"]}}`
	const after = `{"permissions":{"allow":[]}}`
	for name, linked := range map[string]bool{"a folder": false, "a link": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(root, "proj")
			other := filepath.Join(root, "other")
			if !linked {
				other = folder
			}
			file := filepath.Join(folder, "settings.json")
			write := func(path string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(file)
			f, err := OpenSettings(file)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			if err := os.Rename(folder, folder+".was"); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(other, "settings.json"))
			if linked {
				if err := os.Symlink(other, folder); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.CutAllowRules([]string{"Read(//store/packs/)"}); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]string{
				filepath.Join(other, "settings.json"):         before,
				filepath.Join(folder+".was", "settings.json"): after,
			} {
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Errorf("%s = %q %v, want %q", path, data, err, want)
				}
			}
		})
	}
}
