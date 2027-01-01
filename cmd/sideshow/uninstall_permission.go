package main

import (
	"bufio"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ArcavenAE/sideshow/internal/permissions"
)

// offerPermissionRemoval asks whether to remove the Read rule for the store
// from each settings file that has it. Only a typed yes removes it: an empty
// answer, closed input and a stdin that is no terminal all leave it. A file
// that cannot be read or written is reported and left, since the uninstall
// itself is already done. The question can stay open a long time, so on a yes
// installed is asked again, and the rule stays if a pack is there by then.
// Where each file leads is noted before the first question, and a yes changes
// only that file: one that leads elsewhere by then is left.
func offerPermissionRemoval(in io.Reader, out io.Writer, isTerminal bool, packsDir string, files []string, installed func() (bool, error)) error {
	dir := strings.TrimSuffix(packsDir, "/") + "/"
	// The anchored form, and the one an earlier install wrote.
	paths := []string{"/" + dir, dir}
	answers := bufio.NewReader(in)
	targets := make([]string, len(files))
	for i, file := range files {
		// A file that does not resolve is read by its own name, which
		// reports why.
		targets[i] = file
		if target, err := filepath.EvalSymlinks(file); err == nil {
			targets[i] = target
		}
	}
	for i, file := range files {
		target := targets[i]
		allow, err := permissions.AllowRules(target)
		if err != nil {
			_, _ = fmt.Fprintf(out, "warning: %s: %v\n", file, err)
			continue
		}
		var rules []string
		for _, p := range paths {
			if rule := "Read(" + p + ")"; slices.Contains(allow, rule) {
				rules = append(rules, rule)
			}
		}
		if len(rules) == 0 {
			continue
		}
		_, _ = fmt.Fprintf(out, "\nNo pack is left, and %s still allows %s\n", file, strings.Join(rules, " and "))
		if !isTerminal {
			_, _ = fmt.Fprintln(out, "Left in place: stdin is not a terminal, so there is no one to ask.")
			continue
		}
		_, _ = fmt.Fprint(out, "Remove it? [y/N]: ")
		answer, _ := answers.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			_, _ = fmt.Fprintln(out, "\nLeft in place.")
			continue
		}
		switch found, err := installed(); {
		case err != nil:
			_, _ = fmt.Fprintf(out, "Left in place: the registry could not be read: %v\n", err)
			return nil
		case found:
			_, _ = fmt.Fprintln(out, "Left in place: a pack was installed while you were deciding.")
			return nil
		}
		if now, err := filepath.EvalSymlinks(file); err != nil || now != target {
			_, _ = fmt.Fprintf(out, "Left in place: %s changed while you were deciding.\n", file)
			continue
		}
		if err := permissions.CutAllowRules(target, rules); err != nil {
			_, _ = fmt.Fprintf(out, "warning: %s: %v\n", file, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "Removed from %s\n", file)
	}
	return nil
}
