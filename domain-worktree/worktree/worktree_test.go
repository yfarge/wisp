// worktree/worktree_test.go
package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}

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
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}

	// Create worktree checking out existing branch
	if err := Create(wtPath, "existing-branch", ""); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created for existing branch")
	}

	// Cleanup
	if err := Remove(wtPath); err != nil {
		t.Error(err)
	}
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
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}

	// Create worktree with explicit base ref
	if err := Create(wtPath, "new-from-head", "HEAD"); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created with base ref")
	}

	// Cleanup
	if err := Remove(wtPath); err != nil {
		t.Error(err)
	}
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

// A worktree folder deleted by hand stays registered in git; making it
// again forgets that registration, and no other.
func TestCreateAgainAfterTheFolderWasDeletedByHand(t *testing.T) {
	dir, clone, _ := remoteRepos(t)
	wt, other := filepath.Join(dir, "wt"), filepath.Join(dir, "other")
	if err := CreateIn(clone, wt, "feat", ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(clone, other, "elsewhere", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(other); err != nil { // say, on a drive that isn't plugged in
		t.Fatal(err)
	}

	if err := CreateIn(clone, wt, "feat", ""); err != nil {
		t.Fatalf("CreateIn after the folder was deleted: %v", err)
	}
	if !IsWorktree(wt) {
		t.Fatal("no worktree")
	}
	if list := gitIn(t, clone, "worktree", "list"); !strings.Contains(list, "other") {
		t.Errorf("forgot another missing worktree too:\n%s", list)
	}
}

// Whatever is already at the path (a worktree made by hand on another
// branch, or a plain folder) isn't a new worktree, so it isn't taken over.
func TestCreateRefusesAPathThatExists(t *testing.T) {
	dir, clone, _ := remoteRepos(t)
	wt := filepath.Join(dir, "wt")
	if err := CreateIn(clone, wt, "other-branch", ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(clone, wt, "feat", ""); err == nil {
		t.Error("CreateIn took over the worktree already there")
	}

	plain := filepath.Join(dir, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(clone, plain, "feat", ""); err == nil {
		t.Error("CreateIn took over a plain folder")
	}
}

func TestIsLinkedIsTrueOnlyForALinkedWorktree(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	if IsLinked(clone) {
		t.Error("the main checkout counts as a linked worktree")
	}
	if !IsLinked(wt) {
		t.Error("a linked worktree doesn't count")
	}
	if IsLinked(t.TempDir()) {
		t.Error("a plain folder counts")
	}
}
