// Package repopath keeps sideshow's writes inside the repo.
package repopath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// OutsideError reports a write that would land outside the repo.
type OutsideError struct {
	Rel      string // the path as the repo names it
	Resolved string // where the write would land
}

func (e *OutsideError) Error() string {
	return fmt.Sprintf("%s resolves to %s, outside the repo; nothing written. To allow: --allow-outside %s",
		e.Rel, e.Resolved, Quote(e.Resolved))
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./,:@%+=-]+$`)

// Quote writes path so it can be pasted into a POSIX shell. A path of plain
// characters is returned as it stands.
func Quote(path string) string {
	if plainPath.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// MissingTargetError reports a path that is, or is under, a symlink that
// points at nothing. No option allows it.
type MissingTargetError struct {
	Rel  string
	Link string
}

func (e *MissingTargetError) Error() string {
	return fmt.Sprintf("%s: the symlink %s points at nothing; nothing written. Create its target or remove the link",
		e.Rel, e.Link)
}

// Resolve returns the path a write to path lands on. It refuses one that
// lands outside root unless it is a path allowed names, or is beneath a
// folder allowed names. Empty values in allowed name nothing. path need not
// exist yet.
func Resolve(root, path string, allowed []string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve repo root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve repo root: %w", err)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		rel = absPath
	}

	resolved, missing, err := physical(absPath)
	if err != nil {
		return "", err
	}
	if missing != "" {
		return "", &MissingTargetError{Rel: rel, Link: missing}
	}
	if within(resolved, realRoot) {
		return resolved, nil
	}
	for _, a := range allowed {
		if a == "" {
			continue
		}
		abs, err := filepath.Abs(a)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", a, err)
		}
		named, missing, err := physical(abs)
		if err != nil {
			return "", err
		}
		if missing == "" && within(resolved, named) {
			return resolved, nil
		}
	}
	return "", &OutsideError{Rel: rel, Resolved: resolved}
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// physical resolves the symlinks in abs. The final elements may not exist
// yet, so the deepest existing ancestor is resolved and the rest re-joined.
// An element that does not resolve because it is a link is returned as
// missing: a write would follow it to wherever it points.
func physical(abs string) (resolved, missing string, err error) {
	var tail []string
	p := abs
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(append([]string{r}, tail...)...), "", nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("resolve %s: %w", abs, err)
		}
		if info, lerr := os.Lstat(p); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", p, nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", "", fmt.Errorf("resolve %s: no existing ancestor", abs)
		}
		tail = append([]string{filepath.Base(p)}, tail...)
		p = parent
	}
}
