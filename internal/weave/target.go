package weave

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/ArcavenAE/sideshow/internal/repopath"
)

// resolveWriteTarget joins rel onto repoRoot and resolves symlinks before
// returning the absolute path a weave operation may write to. A target whose
// resolved location falls outside the resolved repo root is refused:
// pack.yaml runtime_links symlink store content into the repo (for example
// _bmad/_config pointing at the frozen store version), so a prefix check on
// the unresolved path would let a declaration write through the link and
// corrupt producer-validated store content (aae-orc-a3v6). The check is by
// resolution, never by path spelling: legacy repos carrying a real _bmad/
// tree resolve inside the root and pass unchanged.
func resolveWriteTarget(repoRoot, rel string) (string, error) {
	resolved, err := repopath.Resolve(repoRoot, filepath.Join(repoRoot, rel), nil)
	var outside *repopath.OutsideError
	if errors.As(err, &outside) {
		return "", fmt.Errorf(
			"target %s resolves to %s, outside the repo; refusing to write through a runtime link",
			rel, outside.Resolved)
	}
	return resolved, err
}
