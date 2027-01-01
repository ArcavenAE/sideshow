package main

import "io"

// offerPermissionRemoval asks whether to remove the Read rule for the store
// from each settings file that has it.
func offerPermissionRemoval(in io.Reader, out io.Writer, isTerminal bool, packsDir string, files []string) error {
	return nil
}
