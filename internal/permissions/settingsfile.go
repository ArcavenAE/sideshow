package permissions

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// SettingsFile is a settings file held by its open folder: every read and
// write goes through that folder.
type SettingsFile struct {
	root *os.Root
	dir  string
	name string
}

// OpenSettings opens the folder of the settings file at path, which has its
// links resolved. Close releases it.
func OpenSettings(path string) (*SettingsFile, error) {
	dir := filepath.Dir(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open settings folder: %w", err)
	}
	return &SettingsFile{root: root, dir: dir, name: filepath.Base(path)}, nil
}

// Close releases the folder.
func (f *SettingsFile) Close() error { return f.root.Close() }

// InPlace reports whether the folder's path still names the opened folder.
func (f *SettingsFile) InPlace() bool {
	opened, err := f.root.Stat(".")
	if err != nil {
		return false
	}
	now, err := os.Stat(f.dir)
	return err == nil && os.SameFile(opened, now)
}

// AllowRules returns the rules in every permissions.allow list in the file, a
// repeated key included, which are the lists CutAllowRules visits. A missing
// file has none.
func (f *SettingsFile) AllowRules() ([]string, error) {
	data, err := f.root.ReadFile(f.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	// The walk stops at the end of the first value, so check the whole file.
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse settings: %w", err)
	}
	lists, err := allowLists(data)
	if err != nil {
		return nil, fmt.Errorf("parse settings: %w", err)
	}
	var rules []string
	for _, list := range lists {
		for _, e := range list {
			var rule string
			if json.Unmarshal(data[e.start:e.end], &rule) == nil {
				rules = append(rules, rule)
			}
		}
	}
	return rules, nil
}

// CutAllowRules removes rules from every permissions.allow list in the file.
// Each rule goes with its comma and the space beside it, and every other byte
// stays. Parsing and writing the whole file again would drop duplicate keys and
// round large numbers. A file with no write permission is refused, and so is
// anything but a regular file.
func (f *SettingsFile) CutAllowRules(rules []string) error {
	info, err := f.root.Lstat(f.name)
	if err != nil {
		return fmt.Errorf("check settings: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("it is not a regular file")
	}
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("it is read-only")
	}
	data, err := f.root.ReadFile(f.name)
	if err != nil {
		return fmt.Errorf("read settings: %w", err)
	}
	out, err := cutRules(data, rules)
	if err != nil {
		return fmt.Errorf("parse settings: %w", err)
	}
	return f.replace(out, info.Mode().Perm())
}

// replace writes data to a temp file beside the settings file, with the given
// mode, and renames it over the file.
func (f *SettingsFile) replace(data []byte, mode os.FileMode) error {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Errorf("name temp file: %w", err)
	}
	tmpName := ".tmp-" + f.name + "-" + hex.EncodeToString(b[:])
	tmp, err := f.root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = f.root.Rename(tmpName, f.name)
	}
	if err != nil {
		_ = f.root.Remove(tmpName)
		return fmt.Errorf("replace %s: %w", f.name, err)
	}
	return nil
}
