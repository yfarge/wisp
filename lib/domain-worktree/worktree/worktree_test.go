package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/git/gittest"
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
	err := Remove(context.Background(), "/tmp/definitely-does-not-exist-ws-test")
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
		gittest.Exec(t, repoDir, args...)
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
	if err := Create(context.Background(), wtPath, "test-branch", ""); err != nil {
		t.Fatalf("Create(context.Background(), ) error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created")
	}

	// Remove worktree (pass wtPath as context for git to find the repo)
	if err := Remove(context.Background(), wtPath); err != nil {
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
		gittest.Exec(t, repoDir, args...)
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
	if err := Create(context.Background(), wtPath, "existing-branch", ""); err != nil {
		t.Fatalf("Create(context.Background(), ) error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created for existing branch")
	}

	// Cleanup
	if err := Remove(context.Background(), wtPath); err != nil {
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
		gittest.Exec(t, repoDir, args...)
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
	if err := Create(context.Background(), wtPath, "new-from-head", "HEAD"); err != nil {
		t.Fatalf("Create(context.Background(), ) error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created with base ref")
	}

	// Cleanup
	if err := Remove(context.Background(), wtPath); err != nil {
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
	dir, clone, _ := gittest.RemoteRepos(t)
	wt, other := filepath.Join(dir, "wt"), filepath.Join(dir, "other")
	if err := CreateIn(context.Background(), clone, wt, "feat", ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(context.Background(), clone, other, "elsewhere", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(other); err != nil { // say, on a drive that isn't plugged in
		t.Fatal(err)
	}

	if err := CreateIn(context.Background(), clone, wt, "feat", ""); err != nil {
		t.Fatalf("CreateIn after the folder was deleted: %v", err)
	}
	if !IsWorktree(wt) {
		t.Fatal("no worktree")
	}
	if list := gittest.Run(t, clone, "worktree", "list"); !strings.Contains(list, "other") {
		t.Errorf("forgot another missing worktree too:\n%s", list)
	}
}

// Whatever is already at the path (a worktree made by hand on another
// branch, or a plain folder) isn't a new worktree, so it isn't taken over.
func TestCreateRefusesAPathThatExists(t *testing.T) {
	dir, clone, _ := gittest.RemoteRepos(t)
	wt := filepath.Join(dir, "wt")
	if err := CreateIn(context.Background(), clone, wt, "other-branch", ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(context.Background(), clone, wt, "feat", ""); err == nil {
		t.Error("CreateIn took over the worktree already there")
	}

	plain := filepath.Join(dir, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CreateIn(context.Background(), clone, plain, "feat", ""); err == nil {
		t.Error("CreateIn took over a plain folder")
	}
}

func TestIsLinkedIsTrueOnlyForALinkedWorktree(t *testing.T) {
	_, clone, _ := gittest.RemoteRepos(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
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

// Linked is IsLinked with its error: a folder it can't look in is an
// error, never "not linked". Nothing there, or a plain folder or file,
// isn't linked.
func TestLinkedGivesTheErrorOfAFolderItCantLookIn(t *testing.T) {
	_, clone, _ := gittest.RemoteRepos(t)
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", wt)
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{wt: true, clone: false, t.TempDir(): false, filepath.Join(dir, "none"): false, file: false} {
		if got, err := Linked(path); got != want || err != nil {
			t.Errorf("Linked(%s) = %v, %v; want %v, no error", path, got, err, want)
		}
	}

	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if got, err := Linked(filepath.Join(locked, "wt")); got || err == nil {
		t.Errorf("Linked of a worktree in a folder it can't look in = %v, %v; want an error", got, err)
	}
}

// git worktree add with worktree.useRelativePaths writes a relative gitdir.
func TestBranchReadsAWorktreeWithARelativeGitdir(t *testing.T) {
	dir := t.TempDir()
	admin := filepath.Join(dir, "repo", ".git", "worktrees", "wt")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "HEAD"), []byte("ref: refs/heads/feat\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(dir, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../repo/.git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := Branch(wt); got != "feat" {
		t.Errorf("Branch = %q, want feat", got)
	}
}

func TestBranchOfADetachedHeadIsItsCommit(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	head := "0123456789abcdef0123456789abcdef01234567\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(head), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Branch(dir); got != "01234567" {
		t.Errorf("Branch = %q, want 01234567", got)
	}
	if got := Branch(t.TempDir()); got != "" {
		t.Errorf("Branch of a folder with no .git = %q, want empty", got)
	}
}

func TestLastCommitIsHEADsCommitterDate(t *testing.T) {
	dir := t.TempDir()
	gittest.Exec(t, dir, "init")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-02T03:04:05Z")
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-02T03:04:05Z")
	gittest.Run(t, dir, "commit", "--allow-empty", "-m", "x")
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := LastCommit(context.Background(), dir); !got.Equal(want) {
		t.Errorf("LastCommit = %v, want %v", got, want)
	}
}

func TestLastCommitOfAFolderThatIsntARepoIsZero(t *testing.T) {
	if got := LastCommit(context.Background(), t.TempDir()); !got.IsZero() {
		t.Errorf("LastCommit = %v, want zero", got)
	}
}
