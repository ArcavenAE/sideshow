package bindings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// syncCounter counts the Sync calls on a fake binding.
type syncCounter struct {
	*fakeBinding
	calls *int
}

func (c syncCounter) Sync() (int, []string, error) {
	*c.calls++
	return c.fakeBinding.Sync()
}

// A record that does not load stops sync before any binding writes.
func TestSyncStopsBeforeWritingOnAnUnreadableRecord(t *testing.T) {
	t.Setenv("SIDESHOW_HOME", t.TempDir())
	const record = "schema_version: 0.2.0\nentries:\n" +
		"  - {pack: alpha, version: \"1\", kind: k, path: /x/one, was: a/b}\n"
	if err := os.MkdirAll(filepath.Dir(manifestPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, _, err := runSync([]Binding{
		syncCounter{&fakeBinding{}, &calls},
		syncCounter{&fakeBinding{syncErr: errors.New("boom")}, &calls},
	})
	if err == nil || !strings.Contains(err.Error(), manifestPath()) {
		t.Errorf("err = %v, want one naming %s", err, manifestPath())
	}
	if calls != 0 {
		t.Errorf("%d bindings synced, want none", calls)
	}
	if data, rerr := os.ReadFile(manifestPath()); rerr != nil || string(data) != record {
		t.Errorf("record = %q %v, want it unchanged", data, rerr)
	}
}
