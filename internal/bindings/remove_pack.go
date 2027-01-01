package bindings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/preserve"
	"gopkg.in/yaml.v3"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
)

// KeptEntry is a recorded skill or command that stays, and why.
type KeptEntry struct {
	Path   string
	Reason string
}

// PackRemoval is what an uninstall does to the user-scope skills and
// commands the sync manifest records for a pack. A recorded path is removed
// only while it holds exactly what sync writes from the store; the path alone
// is not evidence, since the manifest is a file anyone can edit.
type PackRemoval struct {
	Remove []ManifestEntry
	Keep   []KeptEntry

	name     string
	versions []string
	all      bool
	// rendered maps a version to a scratch config dir holding what sync
	// writes for it. scratch is their parent.
	rendered map[string]string
	scratch  string
	custom   []CustomSource
	others   map[string]bool
}

func (r *PackRemoval) takes(packName, version string) bool {
	return packName == r.name && (r.all || slices.Contains(r.versions, version))
}

// PlanPackRemoval reads the sync manifest and sorts the pack's records into
// those to remove and those to keep. all takes every record of the pack,
// whatever its version. It writes only to a scratch dir, which Close removes.
// A record that does not name an entry directly in the skills or commands
// folder refuses the whole removal.
func PlanPackRemoval(name string, versions []string, all bool) (_ *PackRemoval, retErr error) {
	// A linked manifest would have its target rewritten.
	if err := pack.CheckInStore(manifestPath()); err != nil {
		return nil, fmt.Errorf("nothing was removed: %w", err)
	}
	m, err := loadManifest()
	if err != nil {
		return nil, fmt.Errorf("nothing was removed: %w", err)
	}
	r := &PackRemoval{name: name, versions: versions, all: all, rendered: map[string]string{}, others: map[string]bool{}}
	defer func() {
		if retErr != nil {
			r.Close()
		}
	}()
	var taken []ManifestEntry
	for _, e := range m.Entries {
		e = e.settle()
		if !r.takes(e.Pack, e.Version) {
			if e.Pack != name {
				r.others[e.Path] = true
			}
			continue
		}
		if err := checkRecordedPath(e.Path); err != nil {
			return nil, fmt.Errorf("nothing was removed: %w", err)
		}
		taken = append(taken, e)
	}
	if len(taken) == 0 {
		return r, nil
	}
	reg, err := loadCustomSources()
	if err != nil {
		return nil, fmt.Errorf("nothing was removed: %w", err)
	}
	r.custom = reg.Sources
	if err := r.render(); err != nil {
		return nil, fmt.Errorf("nothing was removed: %w", err)
	}
	seen := map[string]bool{}
	for _, e := range taken {
		if seen[e.Path] {
			continue
		}
		seen[e.Path] = true
		if _, err := os.Lstat(e.Path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("nothing was removed: check %s: %w", e.Path, err)
		}
		if why := r.cannotShow(e, e.Path); why != "" {
			r.Keep = append(r.Keep, KeptEntry{Path: e.Path, Reason: why})
			continue
		}
		if err := preserve.Check(e.Path); err != nil {
			return nil, fmt.Errorf("nothing was removed: %w", err)
		}
		if err := pack.CheckTreeUnprotected(e.Path); err != nil {
			r.Keep = append(r.Keep, KeptEntry{Path: e.Path, Reason: err.Error()})
			continue
		}
		r.Remove = append(r.Remove, e)
	}
	return r, nil
}

// checkRecordedPath accepts only a clean absolute path whose parent is the
// skills or the commands folder, which is all that sync records. Anything
// else could lead through a link to somewhere sync never wrote.
func checkRecordedPath(path string) error {
	if parent, ok := targetFolder(path); ok {
		return checkPhysical(parent, path)
	}
	skills, commands := filepath.Clean(claudeSkillsDir()), filepath.Clean(claudeCommandsDir())
	return fmt.Errorf("the sync manifest records %s, which is not an entry directly in %s or %s.\n"+
		"If sync ran with another CLAUDE_CONFIG_DIR, run uninstall again with that value. "+
		"'sideshow commands sync' rewrites the record for this one and leaves the files under the other folder",
		path, skills, commands)
}

// targetFolder returns the skills or commands folder that path is directly in,
// when path is clean and absolute.
func targetFolder(path string) (string, bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", false
	}
	parent := filepath.Dir(path)
	return parent, parent == filepath.Clean(claudeSkillsDir()) || parent == filepath.Clean(claudeCommandsDir())
}

// checkPhysical applies the protected-state floor to where path is on disk.
// The skills or commands folder may be a link, which sync writes through too.
func checkPhysical(parent, path string) error {
	real, err := filepath.EvalSymlinks(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve %s: %w", parent, err)
	}
	if err := preserve.Check(filepath.Join(real, filepath.Base(path))); err != nil {
		return fmt.Errorf("%s leads to %s: %w", parent, real, err)
	}
	return nil
}

// render runs the bindings of each installed version being removed against a
// scratch config dir, giving the bytes sync writes.
func (r *PackRemoval) render() (err error) {
	r.scratch, err = os.MkdirTemp("", "sideshow-uninstall-")
	if err != nil {
		return fmt.Errorf("create scratch dir: %w", err)
	}
	old, had := os.LookupEnv("CLAUDE_CONFIG_DIR")
	defer func() {
		var rerr error
		if had {
			rerr = os.Setenv("CLAUDE_CONFIG_DIR", old)
		} else {
			rerr = os.Unsetenv("CLAUDE_CONFIG_DIR")
		}
		if err == nil {
			err = rerr
		}
	}()
	for i, v := range r.versions {
		path := filepath.Join(pack.PacksDir(), r.name, v)
		// A stopped run can leave a version with no folder. Nothing renders
		// for it, so its skills and commands are kept and named.
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		found, err := DiscoverBindings(pack.InstalledPack{Name: r.name, Version: v, Path: path})
		if errors.Is(err, ErrPluginLayout) {
			continue
		}
		if err != nil {
			return err
		}
		dir := filepath.Join(r.scratch, fmt.Sprint(i))
		if err := os.Setenv("CLAUDE_CONFIG_DIR", dir); err != nil {
			return fmt.Errorf("set scratch config dir: %w", err)
		}
		for _, b := range found {
			// A binding that fails leaves a partial render; what it did not
			// write compares unequal and is kept.
			if _, _, err := b.Sync(); err != nil {
				fmt.Fprintf(os.Stderr, "warning: render %s %s/%s: %v\n", r.name, v, b.Kind(), err)
			}
		}
		r.rendered[v] = dir
	}
	return nil
}

// cannotShow says why sideshow cannot show that it wrote what is at at, where
// e.Path is on disk, or "" when what is there is what sync writes.
func (r *PackRemoval) cannotShow(e ManifestEntry, at string) string {
	if r.others[e.Path] {
		return "another pack also records it"
	}
	base := e.ownName()
	parent, folder := filepath.Clean(claudeSkillsDir()), "skills"
	var want []string
	switch e.Kind {
	case "skill-dir", "markdown-command":
		if e.Kind == "markdown-command" {
			parent, folder = filepath.Clean(claudeCommandsDir()), "commands"
		}
		if dir, ok := r.rendered[e.Version]; ok {
			want = append(want, filepath.Join(dir, folder, base))
		}
	case "custom-skill-dir":
		for _, s := range r.custom {
			if s.Pack == r.name {
				want = append(want, filepath.Join(customSkillsDir(s.Project, s.Pack), base))
			}
		}
	}
	if filepath.Dir(e.Path) == parent {
		for _, w := range want {
			if sameAsWritten(w, at) {
				return ""
			}
		}
	}
	return "it differs from what sync writes, or sideshow cannot tell"
}

// sameAsWritten reports whether got has the names, types and bytes of want.
// A link, an added name and an unreadable file are all differences.
func sameAsWritten(want, got string) bool {
	wi, werr := os.Lstat(want)
	gi, gerr := os.Lstat(got)
	if werr != nil || gerr != nil || wi.Mode().Type() != gi.Mode().Type() {
		return false
	}
	if wi.Mode().IsRegular() {
		a, aerr := os.ReadFile(want)
		b, berr := os.ReadFile(got)
		return aerr == nil && berr == nil && bytes.Equal(a, b)
	}
	if !wi.IsDir() {
		return false
	}
	a, aerr := os.ReadDir(want)
	b, berr := os.ReadDir(got)
	if aerr != nil || berr != nil || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name() != b[i].Name() || !sameAsWritten(filepath.Join(want, a[i].Name()), filepath.Join(got, b[i].Name())) {
			return false
		}
	}
	return true
}

// Apply removes the entries, comparing each again just before its removal,
// and drops every record of what was taken, the kept ones too, so that a
// later sync does not remove them as stale. It returns the entries that
// changed since the plan and were kept.
func (r *PackRemoval) Apply() ([]KeptEntry, error) {
	var changed []KeptEntry
	for _, e := range r.Remove {
		e = e.settle()
		if err := checkRecordedPath(e.Path); err != nil {
			return changed, err
		}
		if _, err := os.Lstat(e.Path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var why string
		noted := false
		gone, err := removeEntry(e.Path, func(at string) bool {
			why = r.cannotShow(e, at)
			return why == ""
		}, func(aside string) error {
			noted = true
			return rerecord(e.Path, e.movedTo(aside))
		})
		var unreturned *unreturnedError
		if noted && !gone && !errors.As(err, &unreturned) {
			// It is under its own name, so the record goes back to that.
			err = errors.Join(err, rerecord(e.Path, e))
		}
		if err != nil {
			return changed, err
		}
		if !gone {
			changed = append(changed, KeptEntry{Path: e.Path, Reason: why})
		}
	}
	return changed, r.dropRecords()
}

// rerecord replaces the manifest's record of path with to. The time of the
// last sync stays, since no sync ran.
func rerecord(path string, to ManifestEntry) error {
	if err := pack.CheckInStore(manifestPath()); err != nil {
		return err
	}
	m, err := loadManifest()
	if err != nil {
		return err
	}
	replaced := false
	for i := range m.Entries {
		if m.Entries[i].Pack == to.Pack && m.Entries[i].settle().Path == path {
			m.Entries[i], replaced = to, true
		}
	}
	if !replaced {
		return fmt.Errorf("the sync record has no entry of %s at %s to update", to.Pack, path)
	}
	data, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal sync manifest: %w", err)
	}
	return atomicfile.WriteFile(manifestPath(), data, 0o644)
}

// dropRecords rewrites the manifest without the taken records. The time of
// the last sync stays, since no sync ran.
func (r *PackRemoval) dropRecords() error {
	if err := pack.CheckInStore(manifestPath()); err != nil {
		return err
	}
	m, err := loadManifest()
	if err != nil {
		return err
	}
	entries, failed := len(m.Entries), len(m.Failed)
	m.Entries = slices.DeleteFunc(m.Entries, func(e ManifestEntry) bool { return r.takes(e.Pack, e.Version) })
	m.Failed = slices.DeleteFunc(m.Failed, func(f FailedBinding) bool { return r.takes(f.Pack, f.Version) })
	if len(m.Entries) == entries && len(m.Failed) == failed {
		return nil
	}
	if failed > 0 && len(m.Failed) == 0 {
		complete := true
		m.Complete = &complete
	}
	data, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal sync manifest: %w", err)
	}
	if err := atomicfile.WriteFile(manifestPath(), data, 0o644); err != nil {
		return fmt.Errorf("write sync manifest: %w", err)
	}
	return nil
}

// Close removes the scratch renders.
func (r *PackRemoval) Close() {
	if r.scratch != "" {
		_ = os.RemoveAll(r.scratch)
	}
}
