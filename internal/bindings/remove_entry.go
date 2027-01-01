package bindings

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/preserve"
	"github.com/ArcavenAE/sideshow/internal/treehash"
)

// writtenDir marks a folder in written.
const writtenDir = "dir"

// written holds what the running sync has written: the hash of each file, and
// writtenDir for each folder. It is nil outside a sync.
var written map[string]string

func noteFile(path string, data []byte) {
	if written != nil {
		written[path] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
}

func noteDir(path string) {
	if written != nil {
		written[path] = writtenDir
	}
}

// entryDigest describes the skill or command at path: the bytes of a file, or
// the names, types and bytes under a folder. A link is refused.
func entryDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode().IsRegular() {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("file:%x", sha256.Sum256(data)), nil
	}
	hash, err := treehash.Hash(path)
	if err != nil {
		return "", err
	}
	return "tree:" + hash, nil
}

// ownDigest is the digest to record for path after a sync, or "" when
// something there may not be sync's own. clean says that path matched its
// record before the sync, so what was there and what was written since are
// both sync's. Otherwise everything there must be what this sync wrote.
func ownDigest(path string, clean bool) string {
	digest, err := entryDigest(path)
	if err != nil {
		return ""
	}
	if clean {
		return digest
	}
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var got string
		switch {
		case d.IsDir():
			got = writtenDir
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			got = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		if got == "" || written[p] != got {
			return fmt.Errorf("%s is not what sync wrote", p)
		}
		return nil
	})
	if err != nil {
		return ""
	}
	return digest
}

// removeEntry removes the skill or command at path when unchanged accepts it
// and nothing in it is protected state. The folder that holds it is resolved
// once: unchanged is given the resolved path, and the removal goes through a
// handle on that folder.
func removeEntry(path string, unchanged func(at string) bool) (bool, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	at := filepath.Join(parent, filepath.Base(path))
	if !unchanged(at) {
		return false, nil
	}
	if err := preserve.Check(path); err != nil {
		return false, err
	}
	if err := pack.CheckTreeUnprotected(at); err != nil {
		return false, err
	}
	held, err := root.Stat(".")
	if err != nil {
		return false, err
	}
	if now, err := os.Stat(parent); err != nil || !os.SameFile(held, now) {
		return false, fmt.Errorf("%s changed while it was being checked", parent)
	}
	if err := root.RemoveAll(filepath.Base(path)); err != nil {
		return false, fmt.Errorf("remove %s: %w", path, err)
	}
	return true, nil
}
