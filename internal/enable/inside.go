package enable

import (
	"path/filepath"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/pack"
	"github.com/ArcavenAE/sideshow/internal/repopath"
)

// checkInside refuses a run that would write outside the repo, before it
// writes anything. A file whose content is written through is named as
// itself. For a link or a folder sideshow creates or removes, the folder that
// holds it is named, since a link into the store is meant to leave the repo.
func checkInside(repoDir string, allowed []string, paths ...string) error {
	for _, p := range paths {
		if _, err := repopath.Resolve(repoDir, p, allowed); err != nil {
			return err
		}
	}
	return nil
}

// enableDestinations are the paths an enable of inv writes, under the names
// the bound variant gives them.
func enableDestinations(opts Options, inv *bindings.PluginInventory, prefix string) ([]string, error) {
	bound, err := bindings.BoundInventory(inv, opts.Pack, prefix)
	if err != nil {
		return nil, err
	}
	target := bindings.RepoTarget{RepoDir: opts.RepoDir, Scope: opts.Scope}
	return append(bindings.DestinationFolders(bound, target, opts.Pack), settingsFile(opts.RepoDir, opts.Scope)), nil
}

// CheckDestinations refuses an enable that would write outside the repo. It
// writes nothing, so a caller with writes of its own runs it before them.
func CheckDestinations(opts Options) error {
	if err := opts.normalize(); err != nil {
		return err
	}
	storeRoot, prefix, _, err := resolveStore(&opts)
	if err != nil {
		return err
	}
	inv, err := bindings.DiscoverPluginLayout(pack.InstalledPack{Name: opts.Pack, Version: opts.Version, Path: storeRoot})
	if err != nil {
		return err
	}
	destinations, err := enableDestinations(opts, inv, prefix)
	if err != nil {
		return err
	}
	return checkInside(opts.RepoDir, opts.AllowOutside, destinations...)
}

// removalPaths are the paths a disable changes: the folder that holds each
// recorded artifact it will remove, and the settings file.
func removalPaths(repoDir, settings string, arts []bindings.RepoArtifact) []string {
	var paths []string
	for _, a := range arts {
		if bindings.KnownArtifactKind(a.Kind) {
			paths = append(paths, filepath.Dir(filepath.Join(repoDir, filepath.FromSlash(a.Path))))
		}
	}
	return append(paths, settings)
}
