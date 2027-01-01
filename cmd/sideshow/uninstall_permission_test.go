package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// noPack is the registry still empty at the time of the yes.
func noPack() (bool, error) { return false, nil }

// permissionFile writes a settings file with both forms of the store rule and
// one rule of the user's own.
func permissionFile(t *testing.T, path, packsDir string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"model": "x",
		"permissions": map[string]any{"allow": []string{
			"Read(/" + packsDir + "/)", "Read(" + packsDir + "/)", "Bash(ls)",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeSetupFile(t, path, string(data), 0o644)
}

func allowRules(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s.Permissions.Allow
}

func TestOfferPermissionRemoval(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer   string
		terminal bool
		removed  bool
	}{
		"yes":            {"y\n", true, true},
		"bare enter":     {"\n", true, false},
		"no":             {"n\n", true, false},
		"closed input":   {"", true, false},
		"not a terminal": {"y\n", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "settings.json")
			permissionFile(t, file, "/store/packs")
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := offerPermissionRemoval(strings.NewReader(c.answer), &out, c.terminal, "/store/packs", []string{file}, noPack); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Read(//store/packs/)") {
				t.Errorf("the rule is not named: %q", out.String())
			}
			if c.removed {
				if got := allowRules(t, file); !slices.Equal(got, []string{"Bash(ls)"}) {
					t.Errorf("rules left = %v, want only the user's own", got)
				}
				var rest struct {
					Model string `json:"model"`
				}
				if data, err := os.ReadFile(file); err != nil || json.Unmarshal(data, &rest) != nil || rest.Model != "x" {
					t.Errorf("the rest of the file did not survive: %s %v", data, err)
				}
				return
			}
			if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
				t.Errorf("the file changed without a yes: %s %v", after, err)
			}
		})
	}
}

// Only a file that has the rule is named and rewritten.
func TestOfferPermissionRemovalLeavesAFileWithoutTheRule(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	with, without := filepath.Join(dir, "with.json"), filepath.Join(dir, "without.json")
	permissionFile(t, with, "/store/packs")
	const own = `{"permissions":{"allow":["Bash(ls)"]}}`
	writeSetupFile(t, without, own, 0o644)
	var out strings.Builder
	if err := offerPermissionRemoval(strings.NewReader("y\ny\n"), &out, true, "/store/packs", []string{without, with}, noPack); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), without) {
		t.Errorf("named a file without the rule: %q", out.String())
	}
	if data, err := os.ReadFile(without); err != nil || string(data) != own {
		t.Errorf("rewrote a file without the rule: %s %v", data, err)
	}
	if got := allowRules(t, with); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("rules left = %v, want only the user's own", got)
	}
}

// Uninstall names the rule only once no pack is left, and leaves it unless a
// person says yes.
func TestUninstallOffersThePermissionRuleWithTheLastPack(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.installSkillPack(t, "other", "1.0.0")
	packs := filepath.Join(e.data, "packs")
	file := filepath.Join(e.home, ".claude", "settings.json")
	permissionFile(t, file, packs)
	rule := "Read(/" + packs + "/)"

	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, true)
	if strings.Contains(out, rule) {
		t.Errorf("offered while a pack is left:\n%s", out)
	}
	out, code = e.run(t, "uninstall", "other", "--yes")
	wantExit(t, code, out, true)
	wantText(t, out, rule)
	if got := allowRules(t, file); len(got) != 3 {
		t.Errorf("removed without a yes: %v", got)
	}
}

// A skill whose version folder is gone cannot be compared, so it stays.
func TestUninstallKeepsASyncedSkillWhenItsVersionFolderIsGone(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	e.mustRun(t, "commands", "sync")
	dir := e.versionDir("demo", "1.0.0")
	writable(t, dir)
	moved := filepath.Join(t.TempDir(), "gone")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	// A store folder is read-only; unlock it so cleanup works.
	t.Cleanup(func() {
		_ = filepath.WalkDir(moved, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, true)
	wantPresent(t, e.skill("demo-hello"))
	wantText(t, out, "kept "+e.skill("demo-hello"))
}

// A yes takes out of the file the rule, with its comma and the space beside it.
func TestOfferPermissionRemovalCutsOnlyTheRule(t *testing.T) {
	t.Parallel()
	const rule = `"Read(//store/packs/)"`
	for name, c := range map[string]struct{ before, after string }{
		"duplicate keys": {
			`{"model":"a","model":"b","permissions":{"allow":[` + rule + `]}}`,
			`{"model":"a","model":"b","permissions":{"allow":[]}}`,
		},
		"large numbers": {
			`{"n":12345678901234567890,"f":1.00,"permissions":{"allow":[` + rule + `,"Bash(<a>)"]}}`,
			`{"n":12345678901234567890,"f":1.00,"permissions":{"allow":["Bash(<a>)"]}}`,
		},
		"own spacing": {
			"{\n    \"permissions\": {\n        \"allow\": [\n            \"Bash(ls)\",\n            " + rule + "\n        ]\n    }\n}\n",
			"{\n    \"permissions\": {\n        \"allow\": [\n            \"Bash(ls)\"\n        ]\n    }\n}\n",
		},
		"the same rule under deny": {
			`{"permissions":{"deny":[` + rule + `],"allow":[` + rule + `]}}`,
			`{"permissions":{"deny":[` + rule + `],"allow":[]}}`,
		},
		"both forms in one list": {
			`{"permissions":{"allow":["Read(/store/packs/)", "Bash(ls)", ` + rule + `]}}`,
			`{"permissions":{"allow":["Bash(ls)"]}}`,
		},
		"non-string entries": {
			`{"permissions":{"allow":[1, ` + rule + `, null]}}`,
			`{"permissions":{"allow":[1, null]}}`,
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

// A file with no write permission is the user's word that it stays.
func TestOfferPermissionRemovalLeavesAReadOnlyFile(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	const own = `{"permissions":{"allow":["Read(//store/packs/)"]}}`
	writeSetupFile(t, file, own, 0o444)
	var out strings.Builder
	if err := offerPermissionRemoval(strings.NewReader("y\n"), &out, true, "/store/packs", []string{file}, noPack); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != own {
		t.Errorf("a read-only file was rewritten: %s %v", data, err)
	}
	if !strings.Contains(out.String(), "read-only") {
		t.Errorf("nothing says why it stays: %q", out.String())
	}
}

// A pack installed while the question was open needs the rule, so a yes
// leaves it.
func TestOfferPermissionRemovalKeepsTheRuleWhenAPackWasInstalled(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	permissionFile(t, file, "/store/packs")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	installed := func() (bool, error) { return true, nil }
	if err := offerPermissionRemoval(strings.NewReader("y\n"), &out, true, "/store/packs", []string{file}, installed); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
		t.Errorf("the rule a new pack needs was removed: %s %v", after, err)
	}
	if !strings.Contains(out.String(), "a pack was installed") {
		t.Errorf("nothing says why it stays: %q", out.String())
	}
}

// The warning for a folder settings file that leads outside names what to do,
// and offers no option that uninstall does not have.
func TestUninstallWarnsAboutAFolderSettingsFileThatLeadsOutside(t *testing.T) {
	t.Parallel()
	e := newSetupEnv(t)
	e.installSkillPack(t, "demo", "1.0.0")
	outside := filepath.Join(t.TempDir(), "settings.local.json")
	permissionFile(t, outside, filepath.Join(e.data, "packs"))
	link := filepath.Join(e.repo, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	out, code := e.run(t, "uninstall", "demo", "--yes")
	wantExit(t, code, out, true)
	wantText(t, out, ".claude/settings.local.json leads outside this folder, so it was not checked for the permission",
		"look for Read(/"+filepath.Join(e.data, "packs")+"/) there yourself")
	for _, no := range []string{"--allow-outside", "nothing written"} {
		if strings.Contains(out, no) {
			t.Errorf("output says %q\n%s", no, out)
		}
	}
}
