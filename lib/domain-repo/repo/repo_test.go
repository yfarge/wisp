package repo

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/gateway/git/gittest"
)

func TestDetectRepoName(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-cool-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	gittest.Exec(t, repoDir, "init")

	got, err := DetectRepoNameIn(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("DetectRepoNameIn(%s) error: %v", repoDir, err)
	}
	if got != "my-cool-app" {
		t.Errorf("DetectRepoNameIn(%s) = %q, want %q", repoDir, got, "my-cool-app")
	}
}

func TestDetectRepoNameFromWorktree(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	gittest.Exec(t, repoDir, "init")

	gittest.Exec(t, repoDir, "commit", "--allow-empty", "-m", "init")

	wtDir := filepath.Join(dir, "worktrees", "test")
	gittest.Exec(t, repoDir, "worktree", "add", "-b", "test", wtDir)

	got, err := DetectRepoNameIn(context.Background(), wtDir)
	if err != nil {
		t.Fatalf("DetectRepoNameIn(%s) error: %v", wtDir, err)
	}
	if got != "my-app" {
		t.Errorf("DetectRepoNameIn(%s) = %q, want %q", wtDir, got, "my-app")
	}
}

func TestDetectRepoNameNotGitRepo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir)) // no repo around the temp folder is found

	_, err := DetectRepoNameIn(context.Background(), dir)
	if err == nil {
		t.Fatal("expected error for non-git directory")
	}
}

// repoWithWorktree makes a repo with a commit and a linked worktree, and
// returns both folders, resolved through symlinks as git reports them.
func repoWithWorktree(t *testing.T) (main, wt string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main = filepath.Join(dir, "my-app")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, main, "init")
	gittest.Run(t, main, "commit", "--allow-empty", "-m", "init")
	wt = filepath.Join(dir, "worktrees", "feat")
	gittest.Run(t, main, "worktree", "add", "-b", "feat", wt)
	return main, wt
}

func TestMainCheckout(t *testing.T) {
	main, wt := repoWithWorktree(t)
	if got := MainCheckout(context.Background(), main); got != main {
		t.Errorf("from the main checkout: %q, want %q", got, main)
	}
	if got := MainCheckout(context.Background(), wt); got != main {
		t.Errorf("from a worktree: %q, want %q", got, main)
	}
	if got := MainCheckout(context.Background(), t.TempDir()); got != "" {
		t.Errorf("outside a repo: %q, want none", got)
	}
}

func TestOfIsTheOriginOrTheMainCheckout(t *testing.T) {
	main, wt := repoWithWorktree(t)
	if got := Of(context.Background(), wt); got != main {
		t.Errorf("no origin: %q, want the main checkout %q", got, main)
	}
	gittest.Run(t, main, "remote", "add", "origin", "git@github.com:acme/my-app.git")
	want := NormalizeRemoteURL("git@github.com:acme/my-app.git")
	if got := Of(context.Background(), wt); got != want {
		t.Errorf("with origin: %q, want %q", got, want)
	}
}
