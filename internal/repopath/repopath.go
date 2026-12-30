// Package repopath keeps sideshow's writes inside the repo.
package repopath

// Resolve returns the path a write to path lands on. It refuses a path that
// lands outside root unless allowed names it.
//
// Not implemented yet: the tests come first.
func Resolve(root, path string, allowed []string) (string, error) {
	return "", nil
}
