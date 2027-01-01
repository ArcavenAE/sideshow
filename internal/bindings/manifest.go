package bindings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/preserve"
	"gopkg.in/yaml.v3"
)

// SyncManifest records what the last `commands sync` wrote, per artifact.
// It is the ownership ledger that makes activation flips honest: on the
// next sync, artifacts recorded here but no longer shipped by any active
// pack version are removed instead of lingering as stale mixed-version
// bindings.
type SyncManifest struct {
	SchemaVersion string          `yaml:"schema_version"`
	SyncedAt      string          `yaml:"synced_at"`
	Entries       []ManifestEntry `yaml:"entries"`
	// Complete is false when the sync that wrote this manifest had a
	// failing binding: the entries then merge what succeeded with the
	// previous record, and Failed names what did not sync. A manifest
	// with no such field (schema 0.1.0) reads as complete (sideshow#161).
	Complete *bool           `yaml:"complete,omitempty"`
	Failed   []FailedBinding `yaml:"failed,omitempty"`
}

// FailedBinding names a binding that did not sync, or an entry of it whose
// removal failed or did not finish, and why.
type FailedBinding struct {
	Pack    string `yaml:"pack"`
	Version string `yaml:"version"`
	Kind    string `yaml:"kind"`
	Error   string `yaml:"error"`
}

// IsComplete reports whether the sync that wrote the manifest finished.
// A manifest without the field is complete.
func (m *SyncManifest) IsComplete() bool {
	return m.Complete == nil || *m.Complete
}

// IncompleteNote is the one line status and doctor print while the
// manifest is incomplete, or "" when it is complete:
// "as of <synced_at>; incomplete: <pack>/<kind>, ...".
func (m *SyncManifest) IncompleteNote() string {
	if m.IsComplete() {
		return ""
	}
	names := make([]string, 0, len(m.Failed))
	for _, f := range m.Failed {
		names = append(names, f.Pack+"/"+f.Kind)
	}
	return fmt.Sprintf("as of %s; incomplete: %s", m.SyncedAt, strings.Join(names, ", "))
}

// ManifestEntry is one synced artifact: the destination path plus the
// pack@version and binding kind that produced it.
type ManifestEntry struct {
	Pack    string `yaml:"pack"`
	Version string `yaml:"version"`
	Kind    string `yaml:"kind"`
	Path    string `yaml:"path"`
	// Digest is what sync left at Path, when all of it was sync's own.
	// Without one a stale entry is kept.
	Digest string `yaml:"digest,omitempty"`
	// Was is the entry's own name while Path names the temporary one it is
	// at during a removal.
	Was string `yaml:"was,omitempty"`
}

// manifestPath returns the sync-manifest location inside the sideshow
// data dir (sibling of packs/).
func manifestPath() string {
	return filepath.Join(filepath.Dir(pack.PacksDir()), "sync-manifest.yaml")
}

// loadManifest reads the previous sync manifest. A missing file returns
// an empty manifest, not an error.
// LoadManifest exposes the sync-manifest receipt for read-only
// consumers (doctor). A missing file is an empty manifest, not an
// error; a malformed one is an error.
func LoadManifest() (*SyncManifest, error) {
	return loadManifest()
}

func loadManifest() (*SyncManifest, error) {
	data, err := os.ReadFile(manifestPath())
	if err != nil {
		if os.IsNotExist(err) {
			return &SyncManifest{}, nil
		}
		return nil, fmt.Errorf("read sync manifest: %w", err)
	}
	var m SyncManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse sync manifest %s: %w", manifestPath(), err)
	}
	for _, e := range m.Entries {
		// was is joined to a folder, so it has to be one name in it.
		if e.Was == "." || e.Was == ".." || strings.ContainsAny(e.Was, "/"+string(filepath.Separator)) {
			return nil, fmt.Errorf("parse sync manifest %s: %s: was %q is not a single name", manifestPath(), e.Path, e.Was)
		}
	}
	return &m, nil
}

// saveManifest writes the sync manifest for the just-completed sync.
func saveManifest(entries []ManifestEntry) error {
	complete := true
	return saveManifestWith(entries, &complete, nil)
}

// saveManifestWith writes the manifest with its completeness. A sync that
// finished passes complete true; one that failed part-way passes false and
// the bindings that failed (sideshow#161).
func saveManifestWith(entries []ManifestEntry, complete *bool, failed []FailedBinding) error {
	m := SyncManifest{
		SchemaVersion: "0.2.0",
		SyncedAt:      time.Now().UTC().Format(time.RFC3339),
		Entries:       entries,
		Complete:      complete,
		Failed:        failed,
	}
	data, err := yaml.Marshal(&m)
	if err != nil {
		return fmt.Errorf("marshal sync manifest: %w", err)
	}
	path := manifestPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create sideshow dir: %w", err)
	}
	if err := atomicfile.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write sync manifest: %w", err)
	}
	return nil
}

// staleError reports stale entries a finished sync could not remove.
type staleError struct{ n int }

func (e *staleError) Error() string {
	return fmt.Sprintf("%d stale entries could not be removed; they stay recorded and the next sync tries again", e.n)
}

// ownName is the name an entry was synced under.
func (e ManifestEntry) ownName() string {
	if e.Was != "" {
		return e.Was
	}
	return filepath.Base(e.Path)
}

// settle returns an entry recorded at a temporary name that nothing is at to
// its own name: the run that recorded it stopped before the move.
func (e ManifestEntry) settle() ManifestEntry {
	if e.Was == "" {
		return e
	}
	if _, err := os.Lstat(e.Path); errors.Is(err, fs.ErrNotExist) {
		e.Path, e.Was = filepath.Join(filepath.Dir(e.Path), e.Was), ""
	}
	return e
}

// movedTo is the entry recorded at the temporary path it is being removed from.
func (e ManifestEntry) movedTo(aside string) ManifestEntry {
	e.Was, e.Path = e.ownName(), aside
	return e
}

// reconcile removes artifacts recorded in the previous manifest that are
// absent from the current sync set, then persists the current set. The
// manifest is a plain file that can be edited by hand, so a recorded path is
// removed only when checkStalePath accepts it and it still holds what sync
// left there. Anything else is left, named and no longer recorded. An entry
// whose removal fails stays recorded, for the next sync to try again, and is
// reported in the error. Returns the manifest entries it removed, so the
// caller can name what stopped resolving (aae-orc-86yp6).
func reconcile(current []ManifestEntry) ([]ManifestEntry, error) {
	prev, err := loadManifest()
	if err != nil {
		return nil, err
	}

	currentPaths := make(map[string]struct{}, len(current))
	for _, e := range current {
		currentPaths[e.Path] = struct{}{}
	}

	// A recorded path can name what this sync just wrote under another
	// spelling, as a file system that ignores case allows.
	var written []fs.FileInfo
	for _, e := range current {
		if info, err := os.Lstat(e.Path); err == nil {
			written = append(written, info)
		}
	}

	// unwritten leaves out the records of paths this sync wrote, which current
	// holds.
	unwritten := func(entries []ManifestEntry) []ManifestEntry {
		return slices.DeleteFunc(slices.Clone(entries), func(e ManifestEntry) bool {
			_, ok := currentPaths[e.settle().Path]
			return ok
		})
	}

	var removed, failed []ManifestEntry
	var failures []FailedBinding
	for i, e := range prev.Entries {
		e = e.settle()
		if _, ok := currentPaths[e.Path]; ok {
			continue
		}
		info, statErr := os.Lstat(e.Path)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue // already gone
		}
		if statErr != nil {
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: %v\n", e.Path, statErr)
			continue
		}
		if slices.ContainsFunc(written, func(w fs.FileInfo) bool { return os.SameFile(w, info) }) {
			continue
		}
		if err := checkStalePath(e.Path); err != nil {
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: %v\n", e.Path, err)
			continue
		}
		if e.Digest == "" {
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: there is no record of what it held\n", e.Path)
			continue
		}
		var readErr error
		var moved ManifestEntry
		gone, err := removeEntry(e.Path, func(at string) bool {
			digest, err := entryDigest(at)
			readErr = err
			return err == nil && digest == e.Digest
		}, func(aside string) error {
			// Written before the move, so that a run that stops here
			// leaves a record of where the entry is.
			moved = e.movedTo(aside)
			unfinished := FailedBinding{Pack: e.Pack, Version: e.Version, Kind: e.Kind, Error: "removal did not finish"}
			partial := false
			return saveManifestWith(
				slices.Concat(failed, []ManifestEntry{moved}, unwritten(prev.Entries[i+1:]), current),
				&partial, append(slices.Clone(failures), unfinished))
		})
		var unreturned *unreturnedError
		if errors.As(err, &unreturned) {
			e = moved
		}
		var protected *preserve.ErrProtected
		switch {
		case errors.As(err, &protected):
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: %v\n", e.Path, err)
		case err != nil:
			fmt.Fprintf(os.Stderr, "warning: remove stale %s: %v\n", e.Path, err)
			// A removal can stop part-way. What is left is recorded as it
			// is now when each item of it was listed so before the removal.
			var stopped *stoppedError
			if errors.As(err, &stopped) && stopped.digest != "" {
				e.Digest = stopped.digest
			}
			failed = append(failed, e)
			failures = append(failures, FailedBinding{Pack: e.Pack, Version: e.Version, Kind: e.Kind, Error: err.Error()})
		case !gone && readErr != nil:
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: %v\n", e.Path, readErr)
		case !gone:
			fmt.Fprintf(os.Stderr, "warning: left %s, which sync no longer records: it is not what sync left there\n", e.Path)
		default:
			removed = append(removed, e)
		}
	}

	complete := len(failures) == 0
	if err := saveManifestWith(append(slices.Clone(failed), current...), &complete, failures); err != nil {
		return removed, err
	}
	if len(failed) > 0 {
		return removed, &staleError{len(failed)}
	}
	return removed, nil
}

// checkStalePath refuses a path that is not directly in the skills or commands
// folder, or that is in protected state by name or on disk.
func checkStalePath(path string) error {
	parent, ok := targetFolder(path)
	if !ok {
		return fmt.Errorf("it is not a clean absolute path directly in %s or %s", claudeSkillsDir(), claudeCommandsDir())
	}
	if err := checkPhysical(parent, path); err != nil {
		return err
	}
	return preserve.Check(path)
}

// FormatRemoved renders removed manifest entries as one line per
// artifact, sorted by invocation name: the skill directory name, or the
// command file name without .md. Each line names the pack and version
// the artifact came from, so an operator learns at flip time which names
// stopped resolving (aae-orc-86yp6).
func FormatRemoved(entries []ManifestEntry) []string {
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSuffix(e.ownName(), ".md")
		lines = append(lines, fmt.Sprintf("  %s (%s, from %s %s)", name, e.Kind, e.Pack, e.Version))
	}
	sort.Strings(lines)
	return lines
}

// BoundSkillPaths maps each skill-dir artifact the sync manifest
// records for pack to the user-scope path sideshow wrote it at, keyed
// by skill name. It is the receipt of what is bound, so a name appears
// only when a user-scope copy was actually written. A missing manifest
// is an empty map.
func BoundSkillPaths(packName string) (map[string]string, error) {
	m, err := loadManifest()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range m.Entries {
		if e.Pack == packName && e.Kind == "skill-dir" {
			out[e.ownName()] = e.Path
		}
	}
	return out, nil
}
