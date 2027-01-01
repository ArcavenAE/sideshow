package bindings

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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

// stoppedError is a removal that began and did not finish. digest describes
// what is left, and is "" unless each item left is as it was listed just before
// the removal began.
type stoppedError struct {
	digest string
	err    error
}

func (e *stoppedError) Error() string { return e.err.Error() }
func (e *stoppedError) Unwrap() error { return e.err }

// unreturnedError is a removal that left the entry at its temporary name. It
// does not unwrap to the reason the entry was not removed.
type unreturnedError struct{ err error }

func (e *unreturnedError) Error() string { return e.err.Error() }

// items lists what is at path: each folder, and each file with the hash of its
// bytes, by its place under path.
func items(path string) (map[string]string, error) {
	found := map[string]string{}
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			found[rel] = writtenDir
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			found[rel] = fmt.Sprintf("%x", sha256.Sum256(data))
		default:
			found[rel] = d.Type().String()
		}
		return nil
	})
	return found, err
}

// partOf reports whether everything in left is in whole as it was.
func partOf(left, whole map[string]string) bool {
	for rel, got := range left {
		if whole[rel] != got {
			return false
		}
	}
	return true
}

// asidePrefix starts the temporary name an entry has while it is removed.
const asidePrefix = ".sideshow-removing-"

// afterMove runs once an entry is at its temporary name. Tests set it.
var afterMove = func(aside string) {}

// removeEntry removes the skill or command at path when unchanged accepts it
// and nothing in it is protected state. The folder that holds it is resolved
// once and held open. The entry is moved to a temporary name in that folder,
// checked again there, and removed from there. An entry already at a temporary
// name is not moved again and noted is not told, so the record of where it is
// stays. One that was moved and is not removed is renamed back; where that
// fails the error is an unreturnedError. unchanged is given the resolved path
// the entry is at. Each of noted is told the temporary path before the move,
// and an error from one stops the removal.
func removeEntry(path string, unchanged func(at string) bool, noted ...func(aside string) error) (bool, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	base := filepath.Base(path)
	at := filepath.Join(parent, base)
	accepted := func(at string) (bool, error) {
		if !unchanged(at) {
			return false, nil
		}
		if err := pack.CheckTreeUnprotected(at); err != nil {
			return false, err
		}
		held, err := root.Stat(".")
		if err != nil {
			return false, err
		}
		if now, err := os.Lstat(parent); err != nil || !os.SameFile(held, now) {
			return false, fmt.Errorf("%s changed while it was being checked", parent)
		}
		return true, nil
	}
	if err := preserve.Check(path); err != nil {
		return false, err
	}
	if ok, err := accepted(at); !ok || err != nil {
		return false, err
	}

	aside, moved := base, !strings.HasPrefix(base, asidePrefix)
	if moved {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return false, err
		}
		aside = asidePrefix + hex.EncodeToString(suffix[:])
		for _, note := range noted {
			if err := note(filepath.Join(filepath.Dir(path), aside)); err != nil {
				return false, fmt.Errorf("record the removal of %s: %w", path, err)
			}
		}
		if err := root.Rename(base, aside); err != nil {
			return false, fmt.Errorf("remove %s: %w", path, err)
		}
	}
	// back returns the entry to its name, unless something is there by now.
	back := func() error {
		if !moved {
			return nil
		}
		if _, err := root.Lstat(base); !errors.Is(err, fs.ErrNotExist) {
			return &unreturnedError{fmt.Errorf("%s is in use again; the earlier entry is at %s", path, filepath.Join(parent, aside))}
		}
		if err := root.Rename(aside, base); err != nil {
			return &unreturnedError{fmt.Errorf("the entry is at %s: %w", filepath.Join(parent, aside), err)}
		}
		return nil
	}
	// undo returns the entry after err kept it from being removed. A failed
	// return takes the place of err.
	undo := func(err error) error {
		berr := back()
		switch {
		case berr == nil:
			return err
		case err == nil:
			return berr
		default:
			return &unreturnedError{fmt.Errorf("%v; %w", err, berr)}
		}
	}
	afterMove(filepath.Join(parent, aside))
	ok, err := accepted(filepath.Join(parent, aside))
	if !ok || err != nil {
		return false, undo(err)
	}
	before, err := items(filepath.Join(parent, aside))
	if err != nil {
		return false, undo(err)
	}
	if err := root.RemoveAll(aside); err != nil {
		stopped := &stoppedError{err: fmt.Errorf("remove %s: %w", path, err)}
		if left, lerr := items(filepath.Join(parent, aside)); lerr == nil && partOf(left, before) {
			stopped.digest, _ = entryDigest(filepath.Join(parent, aside))
		}
		if berr := back(); berr != nil {
			stopped.err = &unreturnedError{fmt.Errorf("%v; %v", stopped.err, berr)}
		}
		return false, stopped
	}
	return true, nil
}
