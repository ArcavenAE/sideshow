package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const storeRule = `"Read(//store/packs/)"`

// A repeated key hides nothing: the rule is looked for in every list the cut
// would visit.
func TestOfferPermissionRemovalFindsTheRuleUnderARepeatedKey(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ before, after string }{
		"repeated permissions": {
			`{"permissions":{"allow":[` + storeRule + `]},"permissions":{"allow":["Bash(ls)"]}}`,
			`{"permissions":{"allow":[]},"permissions":{"allow":["Bash(ls)"]}}`,
		},
		"repeated allow": {
			`{"permissions":{"allow":[` + storeRule + `],"allow":["Bash(ls)"]}}`,
			`{"permissions":{"allow":[],"allow":["Bash(ls)"]}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "settings.json")
			writeSetupFile(t, file, c.before, 0o644)
			var out strings.Builder
			if err := offerPermissionRemoval(strings.NewReader("y\n"), &out, true, "/store/packs", []string{file}, noPack); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != c.after {
				t.Errorf("file = %q %v, want %q", data, err, c.after)
			}
		})
	}
}

// answers says yes to each question, running the next step first: what happens
// on disk while the question is open.
type answers struct{ steps []func() }

func (a *answers) Read(p []byte) (int, error) {
	if len(a.steps) == 0 {
		return 0, io.EOF
	}
	a.steps[0]()
	a.steps = a.steps[1:]
	return copy(p, "y\n"), nil
}

// A yes changes only the file that was there when the question was asked.
func TestOfferPermissionRemovalKeepsToTheFileItAskedAbout(t *testing.T) {
	t.Parallel()
	const own = `{"permissions":{"allow":[` + storeRule + `]}}`
	// relink moves path aside and puts a link to target in its place.
	relink := func(t *testing.T, path, target string) {
		t.Helper()
		if err := os.Rename(path, path+".was"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Error(err)
		}
	}
	for name, c := range map[string]struct {
		first bool // a question about another file comes first
		dir   bool // the folder is replaced, not the file
		plain bool // by a folder rather than a link
	}{
		"file replaced":                   {},
		"folder replaced":                 {dir: true},
		"folder replaced by a folder":     {dir: true, plain: true},
		"replaced at an earlier question": {first: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			folder := filepath.Join(root, "proj", ".claude")
			file := filepath.Join(folder, "settings.local.json")
			outside := filepath.Join(root, "outside", "settings.local.json")
			writeSetupFile(t, file, own, 0o644)
			writeSetupFile(t, outside, own, 0o644)
			swap := func() {
				if c.plain {
					if err := os.Rename(folder, folder+".was"); err != nil {
						t.Error(err)
					}
					if err := os.Rename(filepath.Dir(outside), folder); err != nil {
						t.Error(err)
					}
					outside = file
					return
				}
				if c.dir {
					relink(t, folder, filepath.Dir(outside))
					return
				}
				relink(t, file, outside)
			}
			files, steps := []string{file}, []func(){swap}
			if c.first {
				other := filepath.Join(root, "settings.json")
				writeSetupFile(t, other, own, 0o644)
				files, steps = []string{other, file}, []func(){swap, func() {}}
			}
			var out strings.Builder
			if err := offerPermissionRemoval(&answers{steps}, &out, true, "/store/packs", files, noPack); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(outside); err != nil || string(data) != own {
				t.Errorf("a file that was not asked about changed: %q %v", data, err)
			}
		})
	}
}
