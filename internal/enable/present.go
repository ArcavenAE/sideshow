package enable

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ArcavenAE/sideshow/internal/bindings"
	"github.com/ArcavenAE/sideshow/internal/ledger"
)

// MissingFromRepo lists what a ledger row says enable wrote that the repo no
// longer has: a fresh clone at a used path keeps the row and none of the files.
func MissingFromRepo(repoDir, packName string, row ledger.Row) ([]string, error) {
	var missing []string
	arts, _ := parseArtifactStrings(row.Artifacts)
	for _, a := range arts {
		if a.Kind == bindings.ArtifactParentDir {
			continue
		}
		path := filepath.Join(repoDir, filepath.FromSlash(a.Path))
		// Stat follows the compat link, so a dangling one counts as missing.
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, a.Path)
		} else if err != nil {
			return nil, fmt.Errorf("check %s: %w", a.Path, err)
		}
	}
	settings := settingsFile(repoDir, bindings.RepoScope(row.SettingsScope))
	data, err := os.ReadFile(settings)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", settings, err)
	}
	if !strings.Contains(string(data), `"sideshow:`+packName+`"`) {
		missing = append(missing, "the hook entries in "+filepath.Join(".claude", filepath.Base(settings)))
	}
	return missing, nil
}
