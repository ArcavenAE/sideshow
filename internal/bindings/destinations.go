package bindings

import "path/filepath"

// DestinationFolders are the folders in the repo that materializing inv and
// the pack's compat symlink create entries in.
func DestinationFolders(inv *PluginInventory, t RepoTarget, packName string) []string {
	var folders []string
	seen := map[string]bool{}
	add := func(rel string) {
		if !seen[rel] {
			seen[rel] = true
			folders = append(folders, filepath.Join(t.RepoDir, filepath.FromSlash(rel)))
		}
	}
	for _, u := range planUnits(inv, t) {
		add(filepath.ToSlash(filepath.Dir(filepath.FromSlash(u.dstRel))))
	}
	add(compatDir)
	return folders
}
