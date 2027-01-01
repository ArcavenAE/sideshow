package doctor

import (
	"path/filepath"
	"strings"
	"testing"
)

// The record holds digests, so the finding must not say that it has none.
func TestSyncManifestDetailSaysWhatWasChecked(t *testing.T) {
	home := fakeHome(t)
	installVersion(t, home, "alpha", "2.0.0", true)
	registryYAML(t, home, `packs:
  - name: alpha
    version: 2.0.0
    path: `+filepath.Join(home, "packs", "alpha", "current")+`
`)
	present := filepath.Join(home, "bind-present.md")
	write(t, present, "x")
	write(t, filepath.Join(home, "sync-manifest.yaml"), `schema_version: 0.2.0
entries:
  - pack: alpha
    version: 2.0.0
    kind: command
    path: `+present+`
`)
	report, _, err := Run(Options{Layers: []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	found := findBy(report.Findings, "sync-manifest")
	if len(found) != 1 {
		t.Fatalf("sync-manifest findings = %+v, want one", found)
	}
	for _, f := range found {
		if strings.Contains(f.Detail, "no content hashes") {
			t.Errorf("detail = %q", f.Detail)
		}
		if !strings.Contains(f.Detail, "presence and version only") {
			t.Errorf("detail does not say what was checked: %q", f.Detail)
		}
	}
}
