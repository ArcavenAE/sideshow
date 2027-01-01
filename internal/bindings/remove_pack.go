package bindings

import (
	"fmt"
	"os"
	"slices"

	"github.com/ArcavenAE/sideshow/internal/preserve"
)

// PackEntries returns the user-scope artifacts the sync manifest records for
// these versions of a pack, limited to the ones still on disk inside the
// binding target dirs.
func PackEntries(name string, versions []string) ([]ManifestEntry, error) {
	m, err := loadManifest()
	if err != nil {
		return nil, err
	}
	var out []ManifestEntry
	for _, e := range m.Entries {
		if e.Pack != name || !slices.Contains(versions, e.Version) || !withinBindingTargets(e.Path) {
			continue
		}
		if _, err := os.Lstat(e.Path); err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// RemoveEntries removes the listed artifacts and drops every manifest record
// of these versions of the pack. Other packs' records are kept as they were.
func RemoveEntries(name string, versions []string, entries []ManifestEntry) error {
	for _, e := range entries {
		if !withinBindingTargets(e.Path) {
			return fmt.Errorf("refusing removal: %s is outside the binding target dirs", e.Path)
		}
		if err := preserve.Check(e.Path); err != nil {
			return err
		}
		if err := os.RemoveAll(e.Path); err != nil {
			return fmt.Errorf("remove %s: %w", e.Path, err)
		}
	}
	m, err := loadManifest()
	if err != nil {
		return err
	}
	if len(m.Entries) == 0 {
		return nil
	}
	kept := m.Entries[:0]
	for _, e := range m.Entries {
		if e.Pack != name || !slices.Contains(versions, e.Version) {
			kept = append(kept, e)
		}
	}
	return saveManifestWith(kept, m.Complete, m.Failed)
}
