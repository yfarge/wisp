package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDetectRepoName(t *testing.T) {
	// Create a temp git repo
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-cool-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("git", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	// Save and restore working directory
	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}

	got, err := DetectRepoName()
	if err != nil {
		t.Fatalf("DetectRepoName() error: %v", err)
	}
	if got != "my-cool-app" {
		t.Errorf("DetectRepoName() = %q, want %q", got, "my-cool-app")
	}
}

func TestDetectRepoNameFromWorktree(t *testing.T) {
	// Create a temp git repo with a worktree
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Init repo and create initial commit (needed for worktree)
	cmd := exec.Command("git", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	cmd = exec.Command("git", "commit", "--allow-empty", "-m", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	// Create a worktree
	wtDir := filepath.Join(dir, "worktrees", "test")
	cmd = exec.Command("git", "worktree", "add", "-b", "test", wtDir)
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	// Detect from inside the worktree — should still return main repo name
	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(wtDir); err != nil {
		t.Fatal(err)
	}

	got, err := DetectRepoName()
	if err != nil {
		t.Fatalf("DetectRepoName() error: %v", err)
	}
	if got != "my-app" {
		t.Errorf("DetectRepoName() = %q, want %q", got, "my-app")
	}
}

func TestDetectRepoNameNotGitRepo(t *testing.T) {
	dir := t.TempDir()

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	_, err := DetectRepoName()
	if err == nil {
		t.Fatal("expected error for non-git directory")
	}
}
