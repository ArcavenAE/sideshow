package pack

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ArcavenAE/sideshow/internal/preserve"
)

// CheckTreeUnprotected refuses when root or anything below it is protected
// user state. Links are named, not followed.
func CheckTreeUnprotected(root string) error {
	return filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return preserve.Check(path)
	})
}

// UnfreezeDirs restores owner write on the directories under root, which is
// all a removal needs. Files keep their mode: one may be a hard link to a
// file outside the store, and a chmod would change that file too.
func UnfreezeDirs(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if perm := info.Mode().Perm(); perm&0o200 == 0 {
			if err := os.Chmod(path, perm|0o200); err != nil {
				return fmt.Errorf("chmod %s: %w", path, err)
			}
		}
		return nil
	})
}
