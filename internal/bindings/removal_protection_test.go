package bindings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemovalHonorsProtectionThroughALinkedParent(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	keep := filepath.Join(repo, ".factory", "skills", "x", "keep")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", ".factory", "skills"), filepath.Join(repo, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	target := RepoTarget{RepoDir: repo, Scope: ScopeLocal}
	_, err := RemoveRepoArtifacts(target, []RepoArtifact{{Kind: ArtifactSkillDir, Path: ".claude/skills/x"}})
	if err == nil {
		t.Errorf("removal succeeded, want a refusal")
	}
	if _, statErr := os.Stat(keep); statErr != nil {
		t.Errorf("protected file is gone: %v", statErr)
	}
}
