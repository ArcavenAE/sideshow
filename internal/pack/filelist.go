package pack

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
	"gopkg.in/yaml.v3"
)

// A file list records what sideshow wrote into a tree, so that a removal takes
// that and nothing else. It sits under filelists/ in the store and maps a
// slash-separated relative path to "dir", "link:<target>" or "sha256:<hex>".

const listedDir = "dir"

// ListPath is where the file list of tree is kept.
// A tree outside the store has its list beside it.
func ListPath(tree string) string {
	rel, err := filepath.Rel(SideshowDir(), tree)
	if err != nil || !filepath.IsLocal(rel) {
		return filepath.Join(filepath.Dir(tree), ".files-"+filepath.Base(tree))
	}
	return filepath.Join(SideshowDir(), "filelists", rel)
}

func listedFile(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }

// listing is how a list would record what is at path now.
func listing(path string, d fs.DirEntry) (string, error) {
	switch {
	case d.IsDir():
		return listedDir, nil
	case d.Type()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		return "link:" + target, err
	case d.Type().IsRegular():
		data, err := os.ReadFile(path)
		return listedFile(data), err
	}
	return "", nil
}

// walkTree calls fn with every entry below tree and its relative path.
func walkTree(tree string, fn func(path, rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == tree {
			return nil
		}
		if err != nil || path == tree {
			return err
		}
		rel, err := filepath.Rel(tree, path)
		if err != nil {
			return err
		}
		return fn(path, filepath.ToSlash(rel), d)
	})
}

// RecordTree lists everything below tree. Only for a tree sideshow has just
// built, or has just shown to be as it was built.
func RecordTree(tree string) (map[string]string, error) {
	list := map[string]string{}
	err := walkTree(tree, func(path, rel string, d fs.DirEntry) error {
		v, err := listing(path, d)
		list[rel] = v
		return err
	})
	return list, err
}

// ReadFileList returns the list of tree and whether there is one.
func ReadFileList(tree string) (map[string]string, bool, error) {
	data, err := os.ReadFile(ListPath(tree))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read file list: %w", err)
	}
	list := map[string]string{}
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", ListPath(tree), err)
	}
	return list, true, nil
}

// WriteFileList saves the list of tree.
func WriteFileList(tree string, list map[string]string) error {
	data, err := yaml.Marshal(list)
	if err != nil {
		return fmt.Errorf("marshal file list: %w", err)
	}
	path := ListPath(tree)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create file list dir: %w", err)
	}
	if err := atomicfile.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write file list: %w", err)
	}
	return nil
}

// Unlisted returns the paths below tree that the list does not claim as they
// are now: added or changed. A folder that is not listed is named once.
func Unlisted(tree string, list map[string]string) ([]string, error) {
	var out []string
	err := walkTree(tree, func(path, rel string, d fs.DirEntry) error {
		now, err := listing(path, d)
		if err != nil {
			return err
		}
		if now != "" && list[rel] == now {
			return nil
		}
		out = append(out, path)
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	return out, err
}

// RemoveListed removes the files and links below tree that are still as
// listed, then the listed folders and tree itself where empty. It returns what
// stays. Each entry is compared just before it is removed.
func RemoveListed(tree string, list map[string]string) ([]string, error) {
	if _, err := os.Lstat(tree); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err := UnfreezeDirs(tree); err != nil {
		return nil, fmt.Errorf("unlock %s: %w", tree, err)
	}
	var dirs []string
	err := walkTree(tree, func(path, rel string, d fs.DirEntry) error {
		now, err := listing(path, d)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir() && list[rel] != listedDir:
			return fs.SkipDir
		case d.IsDir():
			dirs = append(dirs, path)
		case now != "" && list[rel] == now:
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("remove below %s: %w", tree, err)
	}
	// Deepest first: a child sorts after its parent.
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range append(dirs, tree) {
		entries, err := os.ReadDir(d)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", d, err)
		}
		if len(entries) == 0 {
			if err := os.Remove(d); err != nil {
				return nil, fmt.Errorf("remove %s: %w", d, err)
			}
		}
	}
	return Unlisted(tree, list)
}

// MarkRemoval marks a version as not whole before anything in it is removed,
// so that a run which stops can be finished.
func MarkRemoval(name, version string) (string, error) {
	path := unfinishedMarker(name, version)
	if err := CheckInStore(filepath.Dir(path)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create pack dir: %w", err)
	}
	if err := createMarker(path); err != nil {
		return "", fmt.Errorf("mark removal of %s %s: %w", name, version, err)
	}
	return path, nil
}
