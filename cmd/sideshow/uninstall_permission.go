package main

import (
	"bufio"
	"fmt"
	"io"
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
func offerPermissionRemoval(in io.Reader, out io.Writer, isTerminal bool, packsDir string, files []string, installed func() (bool, error)) error {
	dir := strings.TrimSuffix(packsDir, "/") + "/"
	// The anchored form, and the one an earlier install wrote.
	paths := []string{"/" + dir, dir}
	answers := bufio.NewReader(in)
	for _, file := range files {
		settings, err := permissions.LoadSettings(file)
		if err != nil {
			_, _ = fmt.Fprintf(out, "warning: %s: %v\n", file, err)
			continue
		}
		allow := settings.GetAllowList()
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
		if err := permissions.CutAllowRules(file, rules); err != nil {
			_, _ = fmt.Fprintf(out, "warning: %s: %v\n", file, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "Removed from %s\n", file)
	}
	return nil
}
