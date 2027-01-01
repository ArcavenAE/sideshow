package pack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
	"gopkg.in/yaml.v3"
)

// InstalledPack represents a pack in the registry.
type InstalledPack struct {
	Name        string `yaml:"name"`
	Version     string `yaml:"version"`
	Path        string `yaml:"path"`
	InstalledAt string `yaml:"installed_at,omitempty"`
	// TarballSHA256 is the digest of the signed tarball this version was
	// installed from; empty for a plain-directory install.
	TarballSHA256 string `yaml:"tarball_sha256,omitempty"`
	// Verified is true when the signature and attestation were checked at install.
	Verified bool `yaml:"verified,omitempty"`
	// TreeSHA256 is the tree hash v1 of each installed version of a library,
	// by version; empty for other packs.
	TreeSHA256 map[string]string `yaml:"tree_sha256,omitempty"`
}

// Registry tracks installed packs and project distributions.
type Registry struct {
	Packs    []InstalledPack `yaml:"packs"`
	Projects []Project       `yaml:"projects,omitempty"`
}

// Project tracks a project identified by UUID with one or more installations.
type Project struct {
	ID            string         `yaml:"id"`
	Installations []Installation `yaml:"installations"`
}

// Installation is one checkout of a project at a specific path.
type Installation struct {
	Root     string             `yaml:"root"`
	LastSeen string             `yaml:"last_seen"`
	Manifest string             `yaml:"manifest"`
	Repos    []RepoDistribution `yaml:"repos,omitempty"`
}

// RepoDistribution tracks what was distributed to a single subrepo.
type RepoDistribution struct {
	Name  string             `yaml:"name"`
	Path  string             `yaml:"path"`
	Packs []PackDistribution `yaml:"packs,omitempty"`
}

// PackDistribution tracks one pack's distribution to a repo.
type PackDistribution struct {
	Pack          string                `yaml:"pack"`
	Version       string                `yaml:"version"`
	Scope         string                `yaml:"scope"`
	DistributedAt string                `yaml:"distributed_at"`
	Artifacts     []DistributedArtifact `yaml:"artifacts,omitempty"`
}

// DistributedArtifact records a single artifact placed in a repo.
type DistributedArtifact struct {
	Type      string `yaml:"type"`                 // rules, hook, claude_md, symlink, gitignore
	Path      string `yaml:"path,omitempty"`       // file path relative to repo root
	Checksum  string `yaml:"checksum,omitempty"`   // sha256:hex for file artifacts
	Event     string `yaml:"event,omitempty"`      // for hook type: SessionStart, PreCompact, etc.
	Command   string `yaml:"command,omitempty"`    // for hook type: the command string
	SectionID string `yaml:"section_id,omitempty"` // for claude_md type
	Target    string `yaml:"target,omitempty"`     // for symlink type: what it points to
	Line      string `yaml:"line,omitempty"`       // for gitignore type
}

// FindProject returns the project with the given UUID, or nil.
func (r *Registry) FindProject(id string) *Project {
	for i := range r.Projects {
		if r.Projects[i].ID == id {
			return &r.Projects[i]
		}
	}
	return nil
}

// FindOrCreateProject returns the project with the given UUID,
// creating it if it doesn't exist.
func (r *Registry) FindOrCreateProject(id string) *Project {
	if p := r.FindProject(id); p != nil {
		return p
	}
	r.Projects = append(r.Projects, Project{ID: id})
	return &r.Projects[len(r.Projects)-1]
}

// FindInstallation returns the installation at the given root path, or nil.
func (p *Project) FindInstallation(root string) *Installation {
	for i := range p.Installations {
		if p.Installations[i].Root == root {
			return &p.Installations[i]
		}
	}
	return nil
}

// FindOrCreateInstallation returns the installation at the given root,
// creating it if it doesn't exist.
func (p *Project) FindOrCreateInstallation(root, manifest string) *Installation {
	if inst := p.FindInstallation(root); inst != nil {
		return inst
	}
	p.Installations = append(p.Installations, Installation{
		Root:     root,
		Manifest: manifest,
	})
	return &p.Installations[len(p.Installations)-1]
}

// SideshowDir returns the sideshow data directory.
func SideshowDir() string {
	if d := os.Getenv("SIDESHOW_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "sideshow")
}

// PacksDir returns the packs installation directory.
func PacksDir() string {
	return filepath.Join(SideshowDir(), "packs")
}

// RegistryPath returns the registry file path.
func RegistryPath() string {
	return filepath.Join(SideshowDir(), "registry.yaml")
}

// LoadRegistry loads the pack registry.
func LoadRegistry() (*Registry, error) {
	path := RegistryPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Registry{}, nil
		}
		return nil, fmt.Errorf("read registry: %w", err)
	}
	var reg Registry
	if err := yaml.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("parse registry: %w", err)
	}
	return &reg, nil
}

// SaveRegistry saves the pack registry.
func (r *Registry) Save() error {
	if err := os.MkdirAll(SideshowDir(), 0o755); err != nil {
		return fmt.Errorf("create sideshow dir: %w", err)
	}
	data, err := yaml.Marshal(r)
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	return atomicfile.WriteFile(RegistryPath(), data, 0o644)
}

// ValidateShape returns nil if sourcePath looks like a recognized pack
// shape sideshow knows how to install. Three shapes are accepted today:
//
//  1. bmad installer output — marked by _config/manifest.yaml
//     (the layout npx bmad-method install produces, with or without
//     the _bmad/ prefix)
//  2. sideshow-native pack — marked by pack.yaml at the root
//  3. library: marked by company.toml at the root (see library.go)
//
// Common rejection: an upstream npm source tarball (BMAD-METHOD/
// repo, with src/ + tools/ + package.json but no _config/manifest.yaml)
// is NOT installable as a pack — the upstream installer must run first
// to emit installer output. ValidateShape detects this case and returns
// a specific error pointing at the next step.
func ValidateShape(sourcePath string) error {
	if err := validatePluginManifest(sourcePath); err != nil {
		return err
	}
	if hasFile(sourcePath, "_config", "manifest.yaml") ||
		hasFile(sourcePath, "_bmad", "_config", "manifest.yaml") {
		return nil
	}
	if hasFile(sourcePath, "pack.yaml") || hasFile(sourcePath, libraryFile) {
		return nil
	}

	// Diagnose the most common rejection: looks like an upstream npm
	// source tarball (e.g. tar -xzf bmad-method-6.5.0.tgz).
	if hasFile(sourcePath, "package.json") &&
		(hasDir(sourcePath, "src") || hasDir(sourcePath, "tools")) {
		return fmt.Errorf(
			"source path %q looks like an upstream npm source tarball, "+
				"not an installable pack. Sideshow installs the OUTPUT of "+
				"the upstream installer (which contains _config/manifest.yaml), "+
				"not the source repo. Run the upstream installer first "+
				"(e.g. `npx bmad-method install --output-folder /tmp/build`) "+
				"and pass --from <build-dir>",
			sourcePath,
		)
	}

	return fmt.Errorf(
		"source path %q does not look like a sideshow-installable pack: "+
			"expected an installer-output layout (_config/manifest.yaml), "+
			"a sideshow-native pack (pack.yaml at the root) or a library (company.toml at the root)",
		sourcePath,
	)
}

// ValidateName checks the caller-supplied pack name against the name
// the pack declares for itself in pack.yaml, at the source root or
// under _bmad/ (the installer sibling layout). A declared name is
// authoritative: a mismatch is an error, never a rename, so the store
// cannot hold one pack's content under another pack's name
// (aae-orc-cv1b6). A pack.yaml that exists but will not parse is also
// an error, since it cannot vouch for any name. When both locations
// declare a name and the names differ, the source contradicts itself and
// is refused under any caller name (sideshow#132).
//
// Sources that declare no name (installer output without pack.yaml, or
// a pack.yaml with no name field) keep the caller-supplied name, so
// this check is not a gate on packs built before pack.yaml carried one.
// That case is by design, since nothing in such a source can contradict
// the name, but it is not silent: undeclared says why the source named
// nothing ("installer layout" or "pack.yaml has no name"), and install
// prints it. A declared name returns "". Signed sideshow-packs tarballs
// carry a pack.yaml name, so the verified-release flow always lands in
// the checked case.
func ValidateName(name, sourcePath string) (undeclared string, err error) {
	undeclared = "installer layout"
	var declaredRel, declaredName string // the first declaration read
	for _, rel := range []string{"pack.yaml", filepath.Join("_bmad", "pack.yaml")} {
		data, readErr := os.ReadFile(filepath.Join(sourcePath, rel))
		if readErr != nil {
			continue
		}
		var m struct {
			Name string `yaml:"name"`
		}
		if err := yaml.Unmarshal(data, &m); err != nil {
			return "", fmt.Errorf("cannot read the pack's identity from %s: %w", filepath.Join(sourcePath, rel), err)
		}
		if m.Name == "" {
			undeclared = "pack.yaml has no name"
			continue
		}
		if declaredName == "" {
			declaredRel, declaredName = rel, m.Name
			continue
		}
		if m.Name != declaredName {
			return "", fmt.Errorf(
				"pack name contradiction: %s declares name %q but %s declares name %q; "+
					"a source must name itself one way",
				filepath.Join(sourcePath, declaredRel), declaredName, filepath.Join(sourcePath, rel), m.Name,
			)
		}
	}
	if declaredName == "" {
		return undeclared, nil
	}
	if declaredName != name {
		return "", fmt.Errorf(
			"pack name mismatch: asked to install %q, but %s declares name %q; "+
				"install it as %q (sideshow install %s --from %s)",
			name, filepath.Join(sourcePath, declaredRel), declaredName, declaredName, declaredName, sourcePath,
		)
	}
	return "", nil
}

// Kinds a pack.yaml may declare. An absent kind means an ordinary pack, as
// every pack did before the field existed.
const (
	KindPack    = "pack"
	KindOverlay = "overlay"
)

// ValidateKind checks the kind a pack declares in pack.yaml, at the two
// places ValidateName reads: the source root and _bmad/ (the installer
// layout, whose _bmad/ prefix install strips). The kind is optional; when
// present it must be "pack" or "overlay", and an overlay is never installed
// under the name "wardrobe", which is the wardrobe contents and not a site
// overlay. A pack.yaml that does not decode, or whose kind is not a string,
// is refused and named, never read as an absent kind; only a missing file means there is none. Nothing is copied
// before this runs, so a refusal leaves the store untouched.
func ValidateKind(name, sourcePath string) error {
	for _, rel := range []string{"pack.yaml", filepath.Join("_bmad", "pack.yaml")} {
		path := filepath.Join(sourcePath, rel)
		data, readErr := os.ReadFile(path)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return fmt.Errorf("cannot read the pack kind from %s: %w", path, readErr)
		}
		var m struct {
			Kind string `yaml:"kind"`
		}
		if err := yaml.Unmarshal(data, &m); err != nil {
			return fmt.Errorf("cannot read the pack kind from %s: %w", path, err)
		}
		switch m.Kind {
		case "", KindPack:
		case KindOverlay:
			if name == "wardrobe" {
				return fmt.Errorf(
					"pack kind mismatch: %s declares kind %q, and an overlay is never installed under the name %q "+
						"(the wardrobe is the contents, an overlay sits beside it); install it under its own name",
					path, KindOverlay, name,
				)
			}
		default:
			return fmt.Errorf(
				"unknown pack kind %q in %s: kind is %q or %q, or absent for an ordinary pack",
				m.Kind, path, KindPack, KindOverlay,
			)
		}
	}
	return nil
}

// printUndeclaredNameNote says that the installed name was taken as
// given because the source declares none. Every install path that prints
// "Installed N files" calls it, so the note is never skipped by an early
// return (aae-orc-cv1b6).
func printUndeclaredNameNote(undeclared, name string) {
	if undeclared == "" {
		return
	}
	fmt.Printf("note: the source declares no pack name (%s); installed as %s as given.\n", undeclared, name)
}

func hasFile(root string, parts ...string) bool {
	info, err := os.Stat(filepath.Join(append([]string{root}, parts...)...))
	if err != nil {
		return false
	}
	return !info.IsDir()
}

func hasDir(root string, name string) bool {
	info, err := os.Stat(filepath.Join(root, name))
	if err != nil {
		return false
	}
	return info.IsDir()
}

// hasInstallerSiblingLayout reports whether sourcePath looks like the
// raw output of the upstream bmad installer: an _bmad/ directory
// containing _config/manifest.yaml plus a sibling .claude/skills/
// directory. This is the layout `npx bmad-method install
// --output-folder X` produces. Sideshow can ingest this directly by
// stripping the _bmad/ prefix; without the auto-detect, users have to
// manually restructure before running `sideshow install`.
func hasInstallerSiblingLayout(sourcePath string) bool {
	if !hasFile(sourcePath, "_bmad", "_config", "manifest.yaml") {
		return false
	}
	if !hasDir(sourcePath, ".claude") {
		return false
	}
	// Defensive: if _config/manifest.yaml ALSO exists at the root, the
	// pack has already been unified — don't strip a prefix that isn't
	// load-bearing.
	if hasFile(sourcePath, "_config", "manifest.yaml") {
		return false
	}
	return true
}

// DetectVersion tries to read the version from a pack's manifest.
//
// Supports three --from layouts:
//
//  1. --from path/to/_bmad (the _bmad/ dir itself)
//     manifest at: _config/manifest.yaml
//
//  2. --from path/to/project (project root containing _bmad/)
//     manifest at: _bmad/_config/manifest.yaml
//
//  3. --from path/to/source-repo (BMAD source repo, e.g. BMAD-METHOD)
//     version in: package.json "version" field
//
//  4. Non-BMAD packs: pack.yaml "version" field
func DetectVersion(packPath string) string {
	if v := detectBmadManifestVersion(packPath); v != "" {
		return v
	}
	if v := detectPackageJSONVersion(packPath); v != "" {
		return v
	}
	if v := detectPackYamlVersion(packPath); v != "" {
		return v
	}
	return "unknown"
}

// detectBmadManifestVersion checks for a BMAD _config/manifest.yaml
// at two relative locations: as a direct child (--from points at _bmad/)
// or nested under _bmad/ (--from points at the project root).
func detectBmadManifestVersion(packPath string) string {
	candidates := []string{
		filepath.Join(packPath, "_config", "manifest.yaml"),
		filepath.Join(packPath, "_bmad", "_config", "manifest.yaml"),
	}
	for _, manifest := range candidates {
		data, err := os.ReadFile(manifest)
		if err != nil {
			continue
		}
		var m struct {
			Version      string `yaml:"version"`
			Installation struct {
				Version string `yaml:"version"`
			} `yaml:"installation"`
		}
		if yaml.Unmarshal(data, &m) != nil {
			continue
		}
		if m.Installation.Version != "" {
			return m.Installation.Version
		}
		if m.Version != "" {
			return m.Version
		}
	}
	return ""
}

// detectPackageJSONVersion reads version from a package.json file.
// This handles the BMAD source repo case (e.g. BMAD-METHOD/) where
// no _config/manifest.yaml exists — the manifest is generated during
// installation, not present in the source.
func detectPackageJSONVersion(packPath string) string {
	data, err := os.ReadFile(filepath.Join(packPath, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	return pkg.Version
}

// detectPackYamlVersion reads version from a pack.yaml file.
// This handles non-BMAD packs (spectacle, custom packs, etc.)
func detectPackYamlVersion(packPath string) string {
	data, err := os.ReadFile(filepath.Join(packPath, "pack.yaml"))
	if err != nil {
		return ""
	}
	var m struct {
		Version string `yaml:"version"`
	}
	if yaml.Unmarshal(data, &m) != nil {
		return ""
	}
	return m.Version
}

// Activate points a pack's current symlink at an installed version and
// updates the registry to match. The version must already be installed.
// Bindings are NOT synced here — callers run bindings.Sync after.
func Activate(name, version string) error {
	unlock, err := LockStore()
	if err != nil {
		return err
	}
	defer unlock()
	return ActivateLocked(name, version)
}

// ActivateLocked is Activate for a caller that holds the store lock.
func ActivateLocked(name, version string) error {
	if strings.HasPrefix(version, ".") {
		return fmt.Errorf("pack %s version %q starts with a dot: dot entries are staging leftovers, not installed versions", name, version)
	}
	versionDir := filepath.Join(PacksDir(), name, version)
	// current is written beside the version, so that folder must be in place.
	if err := CheckInStore(versionDir); err != nil {
		return err
	}
	// The registry is written after current, so it is checked before.
	if err := CheckRegistry(); err != nil {
		return err
	}
	info, err := os.Stat(versionDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("pack %s version %s is not installed at %s (run 'sideshow list' to see installed versions)", name, version, versionDir)
	}

	currentLink := filepath.Join(PacksDir(), name, "current")
	if err := flipCurrent(currentLink, version); err != nil {
		return fmt.Errorf("update current symlink: %w", err)
	}

	return UpdateRegistry(func(reg *Registry) error {
		found := false
		for i := range reg.Packs {
			if reg.Packs[i].Name == name {
				reg.Packs[i].Version = version
				found = true
			}
		}
		if !found {
			reg.Packs = append(reg.Packs, InstalledPack{
				Name:        name,
				Version:     version,
				Path:        currentLink,
				InstalledAt: time.Now().UTC().Format(time.RFC3339),
			})
		}
		return nil
	})
}

// InstalledVersions returns every version directory installed for a pack
// (sorted; a dot-prefixed directory is a staging leftover and is skipped) plus the version the current symlink points at ("" if none).
func InstalledVersions(name string) (versions []string, active string, err error) {
	dir := filepath.Join(PacksDir(), name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", err
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "current" && !strings.HasPrefix(e.Name(), ".") {
			versions = append(versions, e.Name())
		}
	}
	sort.Strings(versions)
	active, _ = os.Readlink(filepath.Join(dir, "current"))
	return versions, active, nil
}

// ErrVersionInstalled reports an install that would write over a version
// already in the store.
var ErrVersionInstalled = errors.New("version already installed")

// InstallOptions are the knobs of Install. The zero value does not
// activate and does not replace an installed version.
type InstallOptions struct {
	// Activate flips the current symlink to the installed version. A
	// first install of a pack always activates.
	Activate bool
	// Force allows the install to write over a version already in the
	// store (aae-orc-mobz8).
	Force bool
	// TarballSHA256 and Verified record a signed-release install in the registry.
	TarballSHA256 string
	Verified      bool
}

// unfinishedMarker is a dot file, so version listings never count it.
func unfinishedMarker(name, version string) string {
	return filepath.Join(PacksDir(), name, ".installing-"+version)
}

// UnfinishedMarker returns the marker of an install that did not finish, and
// whether it is there.
func UnfinishedMarker(name, version string) (string, bool, error) {
	found, err := InstallUnfinished(name, version)
	return unfinishedMarker(name, version), found, err
}

// InstallUnfinished reports whether the last install of this version did not
// finish. Versions installed before the marker existed report false.
func InstallUnfinished(name, version string) (bool, error) {
	_, err := os.Lstat(unfinishedMarker(name, version))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check install of %s %s: %w", name, version, err)
	}
	return true, nil
}

// IsLibrary reports whether a source is a library, which Install handles on a
// path of its own.
func IsLibrary(sourcePath string) bool { return hasFile(sourcePath, libraryFile) }

// CheckSource runs, without writing, the checks Install makes on a pack source.
func CheckSource(name, sourcePath string) error {
	if err := ValidateShape(sourcePath); err != nil {
		return err
	}
	if _, err := ValidateName(name, sourcePath); err != nil {
		return err
	}
	if err := ValidateKind(name, sourcePath); err != nil {
		return err
	}
	// The copy keeps exec bits, so the source answers for the installed tree.
	installed, err := installedView(sourcePath)
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}
	at := func(rel string) string { return installed[filepath.Clean(filepath.FromSlash(rel))] }
	if _, err := checkExecManifest(sourcePath, sourcePath, at); err != nil {
		return err
	}
	return nil
}

// strippedPrefix is the source folder whose contents install at the pack root:
// _bmad in the installer sibling layout, and none otherwise.
func strippedPrefix(sourcePath string) string {
	if hasInstallerSiblingLayout(sourcePath) {
		return "_bmad"
	}
	return ""
}

// installedRel is where the copy puts the source path rel. ok is false for the
// stripped folder itself.
func installedRel(rel, strip string) (dest string, ok bool) {
	if strip == "" {
		return rel, true
	}
	if rel == strip {
		return "", false
	}
	return strings.TrimPrefix(rel, strip+string(os.PathSeparator)), true
}

// installedView names, for each path the copy would write, the source path it
// comes from. A later source path wins, as it does in the copy.
func installedView(sourcePath string) (map[string]string, error) {
	strip := strippedPrefix(sourcePath)
	view := map[string]string{}
	err := filepath.WalkDir(sourcePath, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(sourcePath, path)
		if err != nil {
			return err
		}
		if dest, ok := installedRel(rel, strip); ok {
			view[dest] = path
		}
		return nil
	})
	return view, err
}

// InstallFromLocal installs a pack from a local path and refuses to
// replace an installed version. See Install.
func InstallFromLocal(name, sourcePath string, activate bool) error {
	return Install(name, sourcePath, InstallOptions{Activate: activate})
}

// versionInstalled reports whether destDir already holds store content.
// A directory that exists but is empty is not an install.
func versionInstalled(destDir string) (bool, error) {
	entries, err := os.ReadDir(destDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

// Install copies a pack from a local path to the sideshow directory.
// The installed version tree is frozen read-only (aae-orc-dihj).
//
// An install at a version the store already holds is refused unless
// opts.Force is set (aae-orc-mobz8): the store copy may have come from a
// cosign-verified artifact, and a local path under the same version
// label would otherwise replace it with nothing downstream noticing.
// With Force the copy unlocks the frozen version first, writes over it
// without deleting anything (finding-007), and the tree refreezes on
// every exit, including failure, so a partial install fails frozen
// rather than writable.
func Install(name, sourcePath string, opts InstallOptions) (retErr error) {
	unlock, err := LockStore()
	if err != nil {
		return err
	}
	defer unlock()
	activate := opts.Activate
	// Expand ~ in source path
	if strings.HasPrefix(sourcePath, "~/") {
		home, _ := os.UserHomeDir()
		sourcePath = filepath.Join(home, sourcePath[2:])
	}

	// Verify source exists
	info, err := os.Stat(sourcePath)
	if err != nil {
		return fmt.Errorf("source path not found: %s", sourcePath)
	}
	if !info.IsDir() {
		return fmt.Errorf("source path is not a directory: %s", sourcePath)
	}

	// A library has its own install: a stamped version, a recorded tree hash
	// and no write over an installed version.
	if hasFile(sourcePath, libraryFile) {
		return installLibrary(name, sourcePath, opts)
	}

	// Validate pack shape before copying. Sideshow accepts two shapes:
	//   - installer output (bmad-style, marked by _config/manifest.yaml)
	//   - sideshow-native pack (marked by pack.yaml)
	// An npm source tarball (package.json + src/ + tools/) is NOT a pack
	// — the upstream installer must run first to produce installable output.
	if err := ValidateShape(sourcePath); err != nil {
		return err
	}

	// The pack names itself; the caller's label must agree (aae-orc-oihza).
	undeclared, err := ValidateName(name, sourcePath)
	if err != nil {
		return err
	}

	// The kind, if declared, must be one sideshow knows (aae-orc-i0evz).
	if err := ValidateKind(name, sourcePath); err != nil {
		return err
	}

	// A registry that cannot be read or written in place stops the install
	// before it writes.
	if err := CheckRegistry(); err != nil {
		return err
	}
	if _, err := LoadRegistry(); err != nil {
		return err
	}

	// Detect bmad installer-output sibling layout. The upstream
	// installer (npx bmad-method install --output-folder X) writes
	// X/_bmad/ (pack content) AND X/.claude/ (IDE bindings) as siblings.
	// Sideshow's on-disk pack format expects content at the pack root
	// (no _bmad/ prefix) — so when the sibling layout is detected, strip
	// the _bmad/ prefix during copy. .claude/ stays where it is.
	stripPrefix := strippedPrefix(sourcePath)
	if stripPrefix != "" {
		fmt.Println("Detected bmad installer-output layout; unifying _bmad/ + .claude/ into pack root.")
	}

	// Detect version
	version := DetectVersion(sourcePath)
	fmt.Printf("Installing %s %s from %s\n", name, version, sourcePath)

	// Create destination
	destDir := filepath.Join(PacksDir(), name, version)
	if err := CheckInStore(destDir); err != nil {
		return err
	}
	if !opts.Force {
		installed, err := versionInstalled(destDir)
		if err != nil {
			return fmt.Errorf("read store version %s %s: %w", name, version, err)
		}
		if installed {
			return fmt.Errorf(
				"%w: %s %s is already in the store and frozen. "+
					"If an earlier install of this version failed, or you mean to replace it, re-run with --force "+
					"(the copy never deletes, so files only the old source had will remain). "+
					"Only if that install completed, 'sideshow use %s %s' activates it",
				ErrVersionInstalled, name, version, name, version,
			)
		}
	}
	// A list that cannot be trusted stops the install before it writes.
	if _, _, err := ReadFileList(destDir); err != nil {
		return err
	}
	// The copy writes through a link, and an install never makes one.
	if err := refuseLinksIn(destDir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
		return fmt.Errorf("create pack dir: %w", err)
	}
	// Written before the copy and removed once it is verified, so a copy that
	// fails or is killed leaves a sign that this version is not whole.
	marker := unfinishedMarker(name, version)
	if err := createMarker(marker); err != nil {
		return fmt.Errorf("mark install of %s %s: %w", name, version, err)
	}
	// After the marker, so there is no version folder without one.
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create pack dir: %w", err)
	}

	// Unlock-write-refreeze envelope (aae-orc-dihj). A reinstall over a
	// frozen version would otherwise EACCES on the first overwrite; the
	// deferred freeze runs on every return path so the store is never
	// left writable, including after a failed install.
	if err := UnfreezeTree(destDir); err != nil {
		return fmt.Errorf("unlock existing store version %s: %w", destDir, err)
	}
	frozen := false
	defer func() {
		// finish freezes before it removes the mark; a failure after that
		// would leave an error with no mark.
		if frozen {
			return
		}
		if ferr := FreezeTree(destDir); ferr != nil && retErr == nil {
			retErr = fmt.Errorf("freeze store %s: %w", destDir, ferr)
		}
	}()

	// The file list records each thing as it is written, and is saved on
	// every return, so a removal can tell sideshow's files from others. What
	// an earlier install of this version listed stays listed.
	written := map[string]string{}
	listSaved := false
	saveList := func() error {
		list, _, err := ReadFileList(destDir)
		if err != nil {
			return err
		}
		if list == nil {
			list = map[string]string{}
		}
		maps.Copy(list, written)
		listSaved = true
		return WriteFileList(destDir, list)
	}
	defer func() {
		if listSaved {
			return
		}
		if serr := saveList(); serr != nil && retErr == nil {
			retErr = serr
		}
	}()

	// Copy content
	count := 0
	err = filepath.WalkDir(sourcePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(sourcePath, path)
		if err != nil {
			return err
		}

		// Apply installer-output unification: drop the bare _bmad
		// directory itself (we recurse into its contents) and strip
		// the _bmad/ prefix from anything inside it. Sibling .claude/
		// passes through unchanged.
		relPath, ok := installedRel(relPath, stripPrefix)
		if !ok {
			return nil
		}

		destPath := filepath.Join(destDir, relPath)

		if d.IsDir() {
			if relPath != "." {
				written[filepath.ToSlash(relPath)] = listedDir
			}
			return os.MkdirAll(destPath, 0o755)
		}

		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		perm := info.Mode().Perm()

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if err := os.WriteFile(destPath, data, perm); err != nil {
			return fmt.Errorf("write %s: %w", destPath, err)
		}
		// WriteFile applies perm only at create time (and subject to
		// umask); force the exact source mode so exec bits survive
		// reinstalls over an existing tree. The deferred FreezeTree
		// strips write bits afterward, mapping 0755 -> 0555 and never
		// 0444, because the freeze is a mask and this chmod is what
		// preserves the exec bit it masks against.
		if err := os.Chmod(destPath, perm); err != nil {
			return fmt.Errorf("chmod %s: %w", destPath, err)
		}
		written[filepath.ToSlash(relPath)] = listedFile(data)
		count++
		return nil
	})
	if err != nil {
		return fmt.Errorf("copy pack: %w", err)
	}

	// When the pack ships an executable census, the installed tree must
	// match it. The build pipeline treats exec bits as a fatal invariant;
	// the install path must not silently destroy the property at the
	// last hop.
	checked, err := verifyExecManifest(sourcePath, destDir)
	if err != nil {
		return err
	}
	if !checked {
		fmt.Printf("Exec bits not checked: no exec manifest (%s) in this pack.\n", execManifestName)
	}

	// The mark goes last: anything that stops the install before this leaves it.
	finish := func() error {
		if err := FreezeTree(destDir); err != nil {
			return fmt.Errorf("freeze store %s: %w", destDir, err)
		}
		frozen = true
		if err := saveList(); err != nil {
			return err
		}
		if err := os.Remove(marker); err != nil {
			return fmt.Errorf("record the finished install of %s %s: %w", name, version, err)
		}
		return nil
	}

	activation, err := LoadActivation(destDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: read activation contract: %v\n", err)
	}

	// Create/flip the current symlink. A first install always activates
	// (current + registry must exist); later installs honor the caller's
	// activate flag so installing is no longer silently activating.
	currentLink := filepath.Join(PacksDir(), name, "current")
	_, curErr := os.Lstat(currentLink)
	firstInstall := os.IsNotExist(curErr)
	// An install that stopped after it moved current may have left the
	// registry without this version; that one is finished, not skipped.
	unrecorded := false
	if !activate && !firstInstall {
		if target, err := os.Readlink(currentLink); err == nil && target == version {
			reg, err := LoadRegistry()
			if err != nil {
				return err
			}
			unrecorded = !slices.ContainsFunc(reg.Packs, func(p InstalledPack) bool {
				return p.Name == name && p.Version == version
			})
		}
	}
	if !activate && !firstInstall && !unrecorded {
		fmt.Printf("Installed %d files to %s\n", count, destDir)
		printUndeclaredNameNote(undeclared, name)
		fmt.Printf("Not activated: current stays as-is. Run 'sideshow use %s %s' to activate.\n", name, version)
		activation.PrintInstallNotice()
		return finish()
	}
	if err := flipCurrent(currentLink, version); err != nil {
		return fmt.Errorf("create current symlink: %w", err)
	}

	// Update registry
	if err := UpdateRegistry(func(reg *Registry) error {
		// Remove existing entry for this pack
		var filtered []InstalledPack
		// Hashes recorded for library versions outlive this entry.
		var hashes map[string]string
		for _, p := range reg.Packs {
			if p.Name != name {
				filtered = append(filtered, p)
			} else {
				hashes = p.TreeSHA256
			}
		}
		filtered = append(filtered, InstalledPack{
			Name:        name,
			Version:     version,
			Path:        filepath.Join(PacksDir(), name, "current"),
			InstalledAt: time.Now().UTC().Format(time.RFC3339),

			TarballSHA256: opts.TarballSHA256,
			Verified:      opts.Verified,
			TreeSHA256:    hashes,
		})
		reg.Packs = filtered
		return nil
	}); err != nil {
		return fmt.Errorf("update registry: %w", err)
	}

	fmt.Printf("Installed %d files to %s\n", count, destDir)
	printUndeclaredNameNote(undeclared, name)
	if !activate && firstInstall {
		fmt.Printf("--no-activate ignored: this is the first install of %s, so %s is activated.\n", name, version)
	}
	if activation.PluginClass() {
		activation.PrintInstallNotice()
	} else {
		fmt.Println("Run 'sideshow commands sync' to update Claude Code commands.")
	}
	return finish()
}

// createMarker leaves a plain mark that is already there. Anything else at its
// name is replaced by a rename, so a link is never written through and the name
// is never without a mark.
func createMarker(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// refuseLinksIn refuses a version folder that holds a link.
func refuseLinksIn(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == dir {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link, which sideshow install does not make; remove it, then install again", path)
		}
		return nil
	})
}

// execManifestName is the optional executable census emitted by the
// sideshow-packs build pipeline: one pack-root-relative path per line,
// each of which must carry an exec bit in the installed tree.
const execManifestName = "exec-manifest.txt"

// verifyExecManifest checks the installed tree at destDir against the
// pack's exec-manifest.txt when the source ships one. Absence of the
// manifest is not an error, but it is reported: checked is false, so
// the caller can say that no exec bits were verified. Any listed path
// that is missing or non-executable after install is an error.
func verifyExecManifest(sourcePath, destDir string) (checked bool, err error) {
	return checkExecManifest(sourcePath, destDir, func(rel string) string {
		return filepath.Join(destDir, filepath.FromSlash(rel))
	})
}

// checkExecManifest is verifyExecManifest with at naming the file each census
// line stands for; destDir is only named in the error.
func checkExecManifest(sourcePath, destDir string, at func(string) string) (checked bool, err error) {
	data, err := os.ReadFile(filepath.Join(sourcePath, execManifestName))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", execManifestName, err)
	}

	var drift []string
	for _, line := range strings.Split(string(data), "\n") {
		rel := strings.TrimSpace(line)
		if rel == "" || strings.HasPrefix(rel, "#") {
			continue
		}
		info, err := os.Stat(at(rel))
		switch {
		case err != nil:
			drift = append(drift, rel+" (missing)")
		case info.Mode().Perm()&0o100 == 0:
			drift = append(drift, rel+" (not executable)")
		}
	}
	if len(drift) > 0 {
		return true, fmt.Errorf(
			"%s verification failed: installed tree at %s does not match "+
				"the pack's executable census (%d of its entries drifted); "+
				"the store copy should not be used:\n  %s",
			execManifestName, destDir, len(drift), strings.Join(drift, "\n  "),
		)
	}
	return true, nil
}

// List returns all installed packs.
func List() ([]InstalledPack, error) {
	reg, err := LoadRegistry()
	if err != nil {
		return nil, err
	}
	return reg.Packs, nil
}

// FreezeTree strips every write bit under root: 0755 becomes 0555,
// 0644 becomes 0444 — never 0444 for executables, because the mask
// only removes write bits and leaves read and exec intact
// (aae-orc-dihj). The store freezes WHOLE: no exemption, no
// derived-layer chain, no integrity special case (finding-094 round
// 3). The file mode is the only thing preventing an unauthorized
// pack write today (finding-002 F8: no doctor verb, no content
// hashing anywhere near pack content), so a write from a runtime
// skill or a weave op fails loudly here instead of corrupting the
// active version silently (finding-074).
//
// Symlinks are skipped: Chmod follows them, and a bridge link inside
// the tree may point at user-owned content outside the store that
// must not be frozen.
func FreezeTree(root string) error {
	return chmodTree(root, func(perm os.FileMode) os.FileMode {
		return perm &^ 0o222
	})
}

// UnfreezeTree restores owner write under root so install may replace
// a frozen version and a future removal path may drop one. Any writer
// of a declared-mutable store path must use the full
// unlock-write-refreeze envelope: UnfreezeTree, write, then FreezeTree
// in a defer so the tree refreezes even when the write fails
// (aae-orc-dihj; consumers: reinstall here, uninstall aae-orc-d3nq.20,
// weave runtime_links writes aae-orc-a3v6).
func UnfreezeTree(root string) error {
	return chmodTree(root, func(perm os.FileMode) os.FileMode {
		return perm | 0o200
	})
}

func chmodTree(root string, transform func(os.FileMode) os.FileMode) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// DirEntry.Info does not follow symlinks; skip them so the
		// chmod (which does follow) cannot reach outside the tree.
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		perm := info.Mode().Perm()
		next := transform(perm)
		if next == perm {
			return nil
		}
		if err := os.Chmod(path, next); err != nil {
			return fmt.Errorf("chmod %s: %w", path, err)
		}
		return nil
	})
}

// validatePluginManifest refuses a plugin manifest that is not a JSON object.
func validatePluginManifest(sourcePath string) error {
	data, err := os.ReadFile(filepath.Join(sourcePath, ".claude-plugin", "plugin.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read .claude-plugin/plugin.json: %w", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("parse .claude-plugin/plugin.json: %w", err)
	}
	if manifest == nil {
		return errors.New(".claude-plugin/plugin.json is null, not a JSON object")
	}
	return nil
}
