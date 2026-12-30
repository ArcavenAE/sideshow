//go:build unix

package distribute

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ArcavenAE/sideshow/internal/project"
)

// These tests set the umask, which is process-wide, so none of them is
// parallel: Go runs them before the parallel tests of the package resume.

const (
	scriptBody = "#!/bin/sh\necho gather\n"
	plainBody  = "plain data\n"
)

func modePack(t *testing.T) (string, *Manifest) {
	t.Helper()
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })

	root := t.TempDir()
	writeMode(t, filepath.Join(root, "gather"), scriptBody, 0o755)
	writeMode(t, filepath.Join(root, "data"), plainBody, 0o644)
	return root, &Manifest{Files: []FileArtifact{
		{Source: "gather", Target: "bin/gather"},
		{Source: "data", Target: "bin/data"},
	}}
}

func writeMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func wantMode(t *testing.T, repo project.Subrepo, rel string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(filepath.Join(repo.AbsPath, rel))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %04o, want %04o", rel, got, want)
	}
}

func TestDistributeFile_OnlyTheOwnersExecBitOfTheSourceCounts(t *testing.T) {
	for _, tc := range []struct{ source, want os.FileMode }{
		{0o700, 0o755},
		{0o600, 0o644},
	} {
		packRoot, manifest := modePack(t)
		repo := filesRepo(t)
		writeMode(t, filepath.Join(packRoot, "gather"), scriptBody, tc.source)

		ToRepo(repo, manifest, defaultOpts(packRoot))

		wantMode(t, repo, "bin/gather", tc.want)
	}
}

// receiptsFor turns one run's results into the receipts the next run reads.
func receiptsFor(result Result) map[string]string {
	sums := map[string]string{}
	for _, a := range result.Actions {
		sums[a.Artifact.Path] = a.Artifact.Checksum
	}
	return sums
}

func TestDistributeFile_PlacedExecutableSourceIsExecutable(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)

	ToRepo(repo, manifest, defaultOpts(packRoot))

	wantMode(t, repo, "bin/gather", 0o755)
	wantMode(t, repo, "bin/data", 0o644)
}

func TestDistributeFile_CorrectsAWrongModeWhenContentMatches(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))

	if err := os.Chmod(filepath.Join(repo.AbsPath, "bin/gather"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo.AbsPath, "bin/data"), 0o755); err != nil {
		t.Fatal(err)
	}
	result := ToRepo(repo, manifest, opts)

	wantMode(t, repo, "bin/gather", 0o755)
	wantMode(t, repo, "bin/data", 0o644)
	for _, a := range result.Actions {
		if a.Status != "wrote" || !strings.Contains(a.Detail, "mode") {
			t.Errorf("%s: status %q detail %q, want a reported mode correction", a.Path, a.Status, a.Detail)
		}
	}
}

func TestDistributeFile_DryRunReportsAModeCorrectionAndChangesNothing(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))
	writeMode(t, filepath.Join(repo.AbsPath, "bin/gather"), scriptBody, 0o644)

	opts.DryRun = true
	result := ToRepo(repo, manifest, opts)

	a := result.Actions[0]
	if a.Status != "wrote" || !strings.Contains(a.Detail, "would correct mode") {
		t.Errorf("status %q detail %q, want \"would correct mode\"", a.Status, a.Detail)
	}
	wantMode(t, repo, "bin/gather", 0o644)
}

func TestDistributeFile_UpdatedFileTakesTheSourceMode(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody, 0o644)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))

	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody+"echo more\n", 0o755)
	ToRepo(repo, manifest, opts)

	wantMode(t, repo, "bin/gather", 0o755)
}

// Guard: passed before the mode correction existed.
func TestDistributeFile_ModeIsLeftAloneOnFilesSideshowDoesNotOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		receipt bool
	}{
		"user-edited": {body: scriptBody + "echo mine\n", receipt: true},
		"no receipt":  {body: scriptBody},
	} {
		t.Run(name, func(t *testing.T) {
			packRoot, manifest := modePack(t)
			repo := filesRepo(t)
			opts := defaultOpts(packRoot)
			first := ToRepo(repo, manifest, opts)
			if tc.receipt {
				opts.PriorChecksums = receiptsFor(first)
			}
			writeMode(t, filepath.Join(repo.AbsPath, "bin/gather"), tc.body, 0o644)

			ToRepo(repo, manifest, opts)

			wantMode(t, repo, "bin/gather", 0o644)
		})
	}
}

func TestDistributeFile_DryRunWithChangedContentReportsTheModeAndLeavesIt(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody, 0o644)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))
	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody+"echo more\n", 0o755)

	opts.DryRun = true
	result := ToRepo(repo, manifest, opts)

	a := result.Actions[0]
	if a.Status != "wrote" || !strings.Contains(a.Detail, "would correct mode") {
		t.Errorf("status %q detail %q, want \"would correct mode\"", a.Status, a.Detail)
	}
	wantMode(t, repo, "bin/gather", 0o644)
}

func TestDistributeFile_ModeCorrectionChangesOnlyExecBits(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))
	writeMode(t, filepath.Join(repo.AbsPath, "bin/gather"), scriptBody, 0o600)

	ToRepo(repo, manifest, opts)

	wantMode(t, repo, "bin/gather", 0o700)
}

// A symlinked target's mode belongs to whatever it points at.
func TestDistributeFile_ModeOfASymlinkedTargetIsLeftAlone(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))

	outside := filepath.Join(t.TempDir(), "private")
	writeMode(t, outside, scriptBody, 0o600)
	link := filepath.Join(repo.AbsPath, "bin/gather")
	if err := os.Rename(outside, outside+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside+".real", link); err != nil {
		t.Fatal(err)
	}

	ToRepo(repo, manifest, opts)

	wantMode(t, repo, "bin/gather", 0o600)
}

// A link that points at nothing reads as a new file. Writing it would create
// the file wherever the link points, which can be outside the repo.
func TestDistributeFile_RefusesADanglingSymlinkTarget(t *testing.T) {
	for name, dryRun := range map[string]bool{"real run": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			packRoot, manifest := modePack(t)
			repo := filesRepo(t)
			outside := filepath.Join(t.TempDir(), "not-there")
			if err := os.MkdirAll(filepath.Join(repo.AbsPath, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(repo.AbsPath, "bin/gather")); err != nil {
				t.Fatal(err)
			}
			opts := defaultOpts(packRoot)
			opts.DryRun = dryRun

			result := ToRepo(repo, manifest, opts)

			if a := result.Actions[0]; a.Status != "error" || !strings.Contains(a.Detail, "symlink") {
				t.Errorf("status %q detail %q, want an error naming the symlink", a.Status, a.Detail)
			}
			if _, err := os.Lstat(outside); !os.IsNotExist(err) {
				t.Errorf("a file was created outside the repo at the link's end (lstat: %v)", err)
			}
		})
	}
}

// Replacing a file has always dropped setuid and setgid. Correcting its
// execute bits in the same run must not put them back on the new content.
func TestDistributeFile_UpdateStillDropsSetIDBits(t *testing.T) {
	packRoot, manifest := modePack(t)
	repo := filesRepo(t)
	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody, 0o644)
	opts := defaultOpts(packRoot)
	opts.PriorChecksums = receiptsFor(ToRepo(repo, manifest, opts))
	target := filepath.Join(repo.AbsPath, "bin/gather")
	if err := os.Chmod(target, 0o644|os.ModeSetuid|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode()&(os.ModeSetuid|os.ModeSetgid) == 0 {
		t.Skipf("this file system did not keep a set-id bit: %v", before.Mode())
	}
	t.Logf("before the update: %v", before.Mode())
	writeMode(t, filepath.Join(packRoot, "gather"), scriptBody+"echo more\n", 0o755)

	ToRepo(repo, manifest, opts)

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Errorf("mode = %v, want setuid and setgid dropped", info.Mode())
	}
	wantMode(t, repo, "bin/gather", 0o755)
}
