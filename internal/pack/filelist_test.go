package pack

import (
	"os"
	"path/filepath"
	"testing"
)

// A tree a caller placed outside the store still has a floor under its list:
// the folder beside it is taken as it is on disk.
func TestWriteFileList_OutsideTheStoreRefusesALinkIntoProtectedState(t *testing.T) {
	t.Setenv("SIDESHOW_HOME", t.TempDir())
	protected := filepath.Join(t.TempDir(), ".factory", "out")
	if err := os.MkdirAll(protected, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(protected, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileList(filepath.Join(link, "tree"), map[string]string{}); err == nil {
		t.Errorf("a list was written through a link into protected state")
	}
	if _, err := os.Lstat(filepath.Join(protected, ".files-tree")); err == nil {
		t.Errorf("the protected folder holds the list")
	}
}
