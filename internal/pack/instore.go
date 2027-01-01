package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CheckInStore refuses a path whose physical location is outside the store,
// which a link below the store root can cause. The root itself may be a link.
// Callers run it before they create or remove anything at path.
func CheckInStore(path string) error {
	_, err := InStore(path)
	return err
}

// InStore is CheckInStore that also returns where path is on disk, relative to
// the store root.
func InStore(path string) (string, error) {
	root, err := resolveExisting(SideshowDir())
	if err != nil {
		return "", fmt.Errorf("resolve store root: %w", err)
	}
	real, err := resolveExisting(path)
	if err != nil {
		return "", fmt.Errorf("%s resolves outside the store or cannot be resolved: %w", path, err)
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s leads to %s, outside the store %s", path, real, root)
	}
	return rel, nil
}

// resolveExisting follows the links in the part of path that exists and
// appends the rest. A link with no target is an error.
func resolveExisting(path string) (string, error) {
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
