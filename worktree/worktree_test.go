// worktree/worktree_test.go
package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestExists(t *testing.T) {
	dir := t.TempDir()
	if !Exists(dir) {
		t.Errorf("Exists(%q) = false, want true", dir)
	}
	if Exists(dir + "/nonexistent") {
		t.Error("Exists() = true for nonexistent path")
	}
}

func TestRemoveSkipsNonexistent(t *testing.T) {
	err := Remove("/tmp/definitely-does-not-exist-ws-test")
	if err != nil {
		t.Errorf("Remove() error for nonexistent path: %v", err)
	}
}

func TestCreateAndRemove(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")

	wtPath := filepath.Join(dir, "wt-test")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree with new branch
	if err := Create(wtPath, "test-branch", ""); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created")
	}

	// Remove worktree (pass wtPath as context for git to find the repo)
	if err := Remove(wtPath); err != nil {
		t.Fatalf("Remove() error: %v", err)
	}

	if Exists(wtPath) {
		t.Error("worktree still exists after Remove()")
	}
}

func TestCreateWithExistingBranch(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")
	run("branch", "existing-branch")

	wtPath := filepath.Join(dir, "wt-existing")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree checking out existing branch
	if err := Create(wtPath, "existing-branch", ""); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created for existing branch")
	}

	// Cleanup
	Remove(wtPath)
}

func TestCreateWithBaseRef(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")

	wtPath := filepath.Join(dir, "wt-baseref")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree with explicit base ref
	if err := Create(wtPath, "new-from-head", "HEAD"); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created with base ref")
	}

	// Cleanup
	Remove(wtPath)
}

func TestIsWorktreeNeedsAGitEntry(t *testing.T) {
	empty := t.TempDir()
	if IsWorktree(empty) {
		t.Errorf("IsWorktree(empty folder) = true, want false")
	}
	if IsWorktree(empty + "/nonexistent") {
		t.Error("IsWorktree(missing path) = true, want false")
	}
	wt := t.TempDir()
	if err := os.WriteFile(wt+"/.git", []byte("gitdir: /somewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsWorktree(wt) {
		t.Errorf("IsWorktree(folder with .git) = false, want true")
	}
}
