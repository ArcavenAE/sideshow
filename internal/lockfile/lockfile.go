// Package lockfile reads sideshow.lock, the committed per-repo declaration of
// the pack versions a clone needs (aae-orc-d3nq.21).
//
// The lock is what the repo asks for. The per-repo ledger
// (internal/ledger) is what this machine did about it.
package lockfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

// Name is the file name, at the repo root.
const Name = "sideshow.lock"

// SchemaVersion is the only schema this build reads.
const SchemaVersion = "0.1.0"

// Pack is one declared pack.
type Pack struct {
	// Version is the exact version the repo uses.
	Version string `toml:"version"`
	// ActivationRequired means each developer enables the pack in the repo.
	ActivationRequired bool `toml:"activation_required"`
	// SHA256 pins the signed release tarball; empty means no pin.
	SHA256 string `toml:"sha256"`
}

// Lock is the parsed file.
type Lock struct {
	SchemaVersion string          `toml:"schema_version"`
	Packs         map[string]Pack `toml:"packs"`
}

// Names are single path components: both become directories in the store.
var (
	componentRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	sha256RE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// maxSize is far above any real lock.
const maxSize = 1 << 20

// readBounded reads a regular file of at most maxSize bytes.
func readBounded(path string) ([]byte, error) {
	// Non-blocking, so opening a pipe returns; the type is then read from
	// what was opened. A link to a regular file is accepted.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSize {
		return nil, fmt.Errorf("too large: over %d bytes", maxSize)
	}
	return data, nil
}

// Load reads and checks the lock at path. An unknown schema or key is an
// error, so a typo cannot silently drop a pin.
func Load(path string) (*Lock, error) {
	data, err := readBounded(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, linkErr := os.Lstat(path); linkErr == nil {
			return nil, fmt.Errorf("%s is a link to a missing file", path)
		}
		return nil, fmt.Errorf("no %s at %s: the repo declares no packs", Name, path)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", Name, err)
	}
	var lock Lock
	meta, err := toml.Decode(string(data), &lock)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if lock.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%s: schema_version %q is not supported (this sideshow reads %q)", path, lock.SchemaVersion, SchemaVersion)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		keys := make([]string, len(unknown))
		for i, k := range unknown {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown key(s): %s", path, strings.Join(keys, ", "))
	}
	if len(lock.Packs) == 0 {
		return nil, fmt.Errorf("%s: declares no packs", path)
	}
	for _, name := range lock.Names() {
		p := lock.Packs[name]
		if !componentRE.MatchString(name) {
			return nil, fmt.Errorf("%s: invalid pack name %q", path, name)
		}
		if p.Version == "" {
			return nil, fmt.Errorf("%s: pack %s has no version", path, name)
		}
		if !componentRE.MatchString(p.Version) || p.Version == "current" {
			return nil, fmt.Errorf("%s: pack %s has an invalid version %q", path, name, p.Version)
		}
		if p.SHA256 != "" && !sha256RE.MatchString(p.SHA256) {
			return nil, fmt.Errorf("%s: pack %s sha256 must be 64 lowercase hex characters", path, name)
		}
	}
	return &lock, nil
}

// Names returns the declared pack names in a stable order.
func (l *Lock) Names() []string {
	names := make([]string, 0, len(l.Packs))
	for n := range l.Packs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
