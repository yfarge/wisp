package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDetectRepoName(t *testing.T) {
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

	origDir, _ := os.Getwd()
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()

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
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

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

	wtDir := filepath.Join(dir, "worktrees", "test")
	cmd = exec.Command("git", "worktree", "add", "-b", "test", wtDir)
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	origDir, _ := os.Getwd()
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()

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
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Error(err)
		}
	}()

	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	_, err := DetectRepoName()
	if err == nil {
		t.Fatal("expected error for non-git directory")
	}
}

// gitIn runs git in dir and fails the test if it fails.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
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
	gitIn(t, main, "init")
	gitIn(t, main, "commit", "--allow-empty", "-m", "init")
	wt = filepath.Join(dir, "worktrees", "feat")
	gitIn(t, main, "worktree", "add", "-b", "feat", wt)
	return main, wt
}

func TestMainCheckout(t *testing.T) {
	main, wt := repoWithWorktree(t)
	if got := MainCheckout(main); got != main {
		t.Errorf("from the main checkout: %q, want %q", got, main)
	}
	if got := MainCheckout(wt); got != main {
		t.Errorf("from a worktree: %q, want %q", got, main)
	}
	if got := MainCheckout(t.TempDir()); got != "" {
		t.Errorf("outside a repo: %q, want none", got)
	}
}

func TestOfIsTheOriginOrTheMainCheckout(t *testing.T) {
	main, wt := repoWithWorktree(t)
	if got := Of(wt); got != main {
		t.Errorf("no origin: %q, want the main checkout %q", got, main)
	}
	gitIn(t, main, "remote", "add", "origin", "git@github.com:acme/my-app.git")
	want := NormalizeRemoteURL("git@github.com:acme/my-app.git")
	if got := Of(wt); got != want {
		t.Errorf("with origin: %q, want %q", got, want)
	}
}
