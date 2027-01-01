package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ArcavenAE/sideshow/internal/preserve"
)

// CheckInStore refuses a path that is not at its own place in the store on
// disk, or that lies in protected state there. A link below the store root can
// cause either; the root itself may be a link. Callers run it before they
// create or remove anything at path.
func CheckInStore(path string) error {
	root, err := filepath.Abs(SideshowDir())
	if err != nil {
		return fmt.Errorf("resolve store root: %w", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", path, err)
	}
	named, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(named) {
		return fmt.Errorf("%s is outside the store %s", path, root)
	}
	realRoot, err := OnDisk(root)
	if err != nil {
		return fmt.Errorf("resolve store root: %w", err)
	}
	onDisk, err := OnDisk(abs)
	if err != nil {
		return fmt.Errorf("%s resolves outside the store or cannot be resolved: %w", path, err)
	}
	if onDisk != filepath.Join(realRoot, named) {
		return fmt.Errorf("%s leads to %s, which is outside the store or not at its own place in it", path, onDisk)
	}
	return preserve.Check(onDisk)
}

// OnDisk follows the links in the part of path that exists and
// appends the rest. A link with no target is an error.
func OnDisk(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for {
		_, err := os.Lstat(abs)
		if err == nil {
			real, err := filepath.EvalSymlinks(abs)
			if err != nil {
				return "", err
			}
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return filepath.Join(abs, rest), nil
		}
		rest = filepath.Join(filepath.Base(abs), rest)
		abs = parent
	}
}
