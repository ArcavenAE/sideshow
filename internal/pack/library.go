package pack

// A library is a folder with company.toml at its root, the form marvel reads
// from its company roots (docs/marvel-company-target.md). It is installed under
// its own name and version, with the version stamped, the tree hash recorded,
// and nothing written to a version once it is in place.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ArcavenAE/sideshow/internal/treehash"
	"github.com/BurntSushi/toml"
)

const libraryFile = "company.toml"

// The name and version forms marvel accepts for a library's directories.
var (
	libraryNameRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	libraryVersionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// freezeTop takes the write bits off a published version folder. A test makes
// it fail.
var freezeTop = func(dir string) error { return os.Chmod(dir, 0o555) }

// installLibrary installs the library at source. The version folder appears
// only complete: the copy is built in a dot-named folder beside it, which
// readers skip, and renamed into place. A folder left by a failure is never
// deleted.
func installLibrary(name, source string, opts InstallOptions) error {
	if opts.Force {
		return fmt.Errorf("--force is refused for a library: an installed version is never written again")
	}
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		return fmt.Errorf("resolve source path: %w", err)
	}

	manifest := filepath.Join(source, libraryFile)
	if info, err := os.Lstat(manifest); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", manifest)
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		return fmt.Errorf("read %s: %w", manifest, err)
	}
	var keys map[string]any
	if _, err := toml.Decode(string(data), &keys); err != nil {
		return fmt.Errorf("parse %s: %w", manifest, err)
	}
	if declared, _ := keys["name"].(string); declared != name {
		return fmt.Errorf("library name mismatch: asked to install %q, but %s declares name %q", name, manifest, declared)
	}
	if !libraryNameRE.MatchString(name) {
		return fmt.Errorf("library name %q is not a safe folder name", name)
	}
	// A pack.yaml beside company.toml must agree on the name.
	if _, err := ValidateName(name, source); err != nil {
		return err
	}
	if err := ValidateKind(name, source); err != nil {
		return err
	}
	if _, ok := keys["source"]; !ok {
		return fmt.Errorf("%s has no source: the library's own build step writes it", manifest)
	}

	tracked, err := gitTracksLibrary(source)
	if err != nil {
		return err
	}
	raw, versionSet := keys["version"]
	version, _ := raw.(string)
	switch {
	case versionSet && !safeVersion(version):
		return fmt.Errorf("version %q in %s is not a safe folder name", fmt.Sprint(raw), manifest)
	case !versionSet && !tracked:
		return fmt.Errorf("%s has no version, and git does not track it, so there is no commit to name a version by", manifest)
	}
	if tracked {
		if err := requireCleanLibrary(source); err != nil {
			return err
		}
	} else {
		fmt.Printf("note: %s could not be checked for uncommitted files: git does not track its %s.\n", source, libraryFile)
	}
	if !versionSet {
		if version, err = commitVersion(source); err != nil {
			return err
		}
		if data, err = stampVersion(data, version); err != nil {
			return err
		}
	}
	if err := checkLibraryTree(source); err != nil {
		return err
	}

	nameDir := filepath.Join(PacksDir(), name)
	dest := filepath.Join(nameDir, version)
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("read store version %s %s: %w", name, version, err)
		}
		return fmt.Errorf("%w: %s %s is in the store, and a library version is never written again. "+
			"'sideshow use %s %s' activates it", ErrVersionInstalled, name, version, name, version)
	}

	fmt.Printf("Installing %s %s from %s\n", name, version, source)
	if err := os.MkdirAll(nameDir, 0o755); err != nil {
		return fmt.Errorf("create pack dir: %w", err)
	}
	partial, err := os.MkdirTemp(nameDir, "."+version+".*.partial")
	if err != nil {
		return fmt.Errorf("create partial dir: %w", err)
	}
	count, hash, err := buildLibrary(source, partial, data)
	if err == nil {
		err = publishLibrary(partial, dest)
	}
	if err != nil {
		return fmt.Errorf("install library: %w\nwhat was copied is left at %s", err, partial)
	}

	activated, err := recordLibrary(name, version, hash, opts)
	if err != nil {
		return fmt.Errorf("%s %s is in the store but was not recorded: %w", name, version, err)
	}
	fmt.Printf("Installed %d files to %s\n", count, dest)
	fmt.Printf("Tree hash: %s\n", hash)
	switch {
	case !activated:
		fmt.Printf("Not activated: current stays as-is. Run 'sideshow use %s %s' to activate.\n", name, version)
	case !opts.Activate:
		fmt.Printf("--no-activate ignored: this is the first install of %s, so %s is activated.\n", name, version)
	}
	return nil
}

func safeVersion(v string) bool {
	return v != "current" && libraryVersionRE.MatchString(v)
}

// gitOutput runs git in dir, ignoring any repository the environment names.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", args[0], dir, err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// gitTracksLibrary reports whether git tracks the library's company.toml.
// A folder in no checkout, or one a build step wrote and git does not track,
// is false. A git failure other than those is an error, so a checkout git
// will not read is never taken for a plain folder.
func gitTracksLibrary(dir string) (bool, error) {
	if _, err := gitOutput(dir, "rev-parse", "--git-dir"); err != nil {
		if errors.Is(err, exec.ErrNotFound) || strings.Contains(err.Error(), "not a git repository") {
			return false, nil
		}
		return false, err
	}
	out, err := gitOutput(dir, "ls-files", "-z", "--", libraryFile)
	if err != nil {
		return false, err
	}
	return out != "", nil
}

// requireCleanLibrary refuses uncommitted or ignored files in the library
// folder, which would change the tree hash from one host to the next.
func requireCleanLibrary(dir string) error {
	out, err := gitOutput(dir, "status", "--porcelain", "-z", "--ignored", "--untracked-files=all", "--", ".")
	if err != nil {
		return err
	}
	var files []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		if len(fields[i]) < 4 {
			continue
		}
		files = append(files, fields[i][3:])
		if fields[i][0] == 'R' || fields[i][0] == 'C' {
			i++ // the path it was renamed or copied from
		}
	}
	if len(files) > 0 {
		return fmt.Errorf("uncommitted or ignored files in %s (paths from the repo root):\n  %s",
			dir, strings.Join(files, "\n  "))
	}
	return nil
}

// commitVersion names a version by the HEAD commit: <commit date>-<short sha>.
func commitVersion(dir string) (string, error) {
	out, err := gitOutput(dir, "log", "-1", "--format=%cs %H")
	if err != nil {
		return "", err
	}
	date, sha, ok := strings.Cut(strings.TrimSpace(out), " ")
	if !ok || len(sha) < 7 || !safeVersion(date+"-"+sha[:7]) {
		return "", fmt.Errorf("cannot read a version from the HEAD commit of %s: %q", dir, out)
	}
	return date + "-" + sha[:7], nil
}

// stampVersion inserts one version line above the first key or table, below
// any opening comments, and leaves every other byte alone.
func stampVersion(data []byte, version string) ([]byte, error) {
	at := 0
	if bytes.HasPrefix(data, []byte("\ufeff")) {
		at = len("\ufeff")
	}
	for at < len(data) {
		end := bytes.IndexByte(data[at:], '\n')
		if end < 0 {
			break
		}
		if line := bytes.TrimSpace(data[at : at+end]); len(line) > 0 && line[0] != '#' {
			break
		}
		at += end + 1
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	out := append([]byte{}, data[:at]...)
	out = append(out, `version = "`+version+`"`+eol...)
	out = append(out, data[at:]...)

	var keys map[string]any
	if _, err := toml.Decode(string(out), &keys); err != nil || keys["version"] != version {
		return nil, fmt.Errorf("could not stamp version %s into %s", version, libraryFile)
	}
	return out, nil
}

// walkLibrary visits every entry of the library except git's own data.
func walkLibrary(root string, fn func(path, rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return fn(path, rel, d)
	})
}

// checkLibraryTree refuses, before anything is written, what would not install
// the same on every host.
func checkLibraryTree(root string) error {
	return walkLibrary(root, func(path, rel string, d fs.DirEntry) error {
		switch typ := d.Type(); {
		case typ.IsDir():
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				return fmt.Errorf("empty directory %s: git does not carry it, so the tree hash would differ by host", rel)
			}
		case typ&fs.ModeSymlink != 0:
			return checkLibraryLink(root, path, rel)
		case !typ.IsRegular():
			return fmt.Errorf("%s is not a file, a directory or a symlink", rel)
		}
		return nil
	})
}

// checkLibraryLink accepts only a relative link to something that exists
// inside the library.
func checkLibraryLink(root, path, rel string) error {
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	outside := func(p string) bool {
		return p == ".." || strings.HasPrefix(p, ".."+string(os.PathSeparator))
	}
	if filepath.IsAbs(target) || outside(filepath.Join(filepath.Dir(rel), target)) {
		return fmt.Errorf("symlink %s (to %s) is absolute or leads out of the library", rel, target)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("symlink %s (to %s) points at nothing: %w", rel, target, err)
	}
	within, err := filepath.Rel(root, resolved)
	if err != nil || outside(within) {
		return fmt.Errorf("symlink %s (to %s) leads out of the library", rel, target)
	}
	return nil
}

// buildLibrary copies the library into partial, with manifest as its
// company.toml, freezes it and returns the file count and tree hash.
func buildLibrary(source, partial string, manifest []byte) (count int, hash string, err error) {
	err = walkLibrary(source, func(path, rel string, d fs.DirEntry) error {
		dest := filepath.Join(partial, rel)
		if d.IsDir() {
			return os.Mkdir(dest, 0o755)
		}
		count++
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, dest)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data := manifest
		if rel != libraryFile {
			if data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		if err := os.WriteFile(dest, data, info.Mode().Perm()); err != nil {
			return err
		}
		// The umask may have narrowed the mode, and exec bits must survive.
		return os.Chmod(dest, info.Mode().Perm())
	})
	if err != nil {
		return 0, "", fmt.Errorf("copy library: %w", err)
	}
	if _, err := verifyExecManifest(source, partial); err != nil {
		return 0, "", err
	}
	if hash, err = treehash.Hash(partial); err != nil {
		return 0, "", err
	}
	if err := FreezeTree(partial); err != nil {
		return 0, "", fmt.Errorf("freeze library: %w", err)
	}
	return count, hash, nil
}

// publishLibrary renames the built folder to its version name. The top folder
// stays writable until then, since a rename needs it.
func publishLibrary(partial, dest string) error {
	if err := os.Chmod(partial, 0o755); err != nil {
		return err
	}
	if err := os.Rename(partial, dest); err != nil {
		return err
	}
	if err := freezeTop(dest); err != nil {
		return fmt.Errorf("freeze %s: %w", dest, err)
	}
	return nil
}

// recordLibrary activates the version if asked, or if it is the first install,
// and records its tree hash beside those of the versions already there.
func recordLibrary(name, version, hash string, opts InstallOptions) (activated bool, err error) {
	currentLink := filepath.Join(PacksDir(), name, "current")
	_, curErr := os.Lstat(currentLink)
	activated = opts.Activate || errors.Is(curErr, fs.ErrNotExist)
	if activated {
		if err := flipCurrent(currentLink, version); err != nil {
			return false, fmt.Errorf("create current symlink: %w", err)
		}
	}
	err = UpdateRegistry(func(reg *Registry) error {
		at := -1
		for i := range reg.Packs {
			if reg.Packs[i].Name == name {
				at = i
			}
		}
		if at < 0 {
			current, err := os.Readlink(currentLink)
			if err != nil {
				return err
			}
			reg.Packs = append(reg.Packs, InstalledPack{Name: name, Version: current, Path: currentLink})
			at = len(reg.Packs) - 1
		}
		entry := &reg.Packs[at]
		if entry.TreeSHA256 == nil {
			entry.TreeSHA256 = map[string]string{}
		}
		entry.TreeSHA256[version] = hash
		if activated {
			entry.Version = version
			entry.Path = currentLink
			entry.InstalledAt = time.Now().UTC().Format(time.RFC3339)
			entry.TarballSHA256 = opts.TarballSHA256
			entry.Verified = opts.Verified
		}
		return nil
	})
	return activated, err
}
