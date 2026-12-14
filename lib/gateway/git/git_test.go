// gateway/git/git_test.go
package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// run runs git in dir and fails the test if it does.
func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir,
		"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRepo makes a repo on branch main with one commit.
func newRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-q", "-b", "main")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	return dir
}

func TestRefExists(t *testing.T) {
	dir := newRepo(t)
	if !RefExists(context.Background(), dir, "refs/heads/main") {
		t.Error("refs/heads/main should exist")
	}
	if RefExists(context.Background(), dir, "refs/heads/nope") {
		t.Error("refs/heads/nope should not exist")
	}
}

func TestStatusPorcelainShowsUntracked(t *testing.T) {
	dir := newRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := StatusPorcelain(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "?? new.txt") {
		t.Errorf("status = %q, want it to list new.txt", out)
	}
}

func TestOnBranchFalseWhenDetached(t *testing.T) {
	dir := newRepo(t)
	if !OnBranch(context.Background(), dir) {
		t.Error("a fresh repo is on a branch")
	}
	run(t, dir, "checkout", "-q", "--detach")
	if OnBranch(context.Background(), dir) {
		t.Error("a detached HEAD is not on a branch")
	}
}

func TestCommonDirOfWorktree(t *testing.T) {
	dir := newRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	run(t, dir, "worktree", "add", "-q", "-b", "other", wt)
	out, err := CommonDir(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), filepath.Join(dir, ".git"); got != want {
		t.Errorf("common dir = %q, want %q", got, want)
	}
}

func TestLastCommitUnix(t *testing.T) {
	dir := newRepo(t)
	out, err := LastCommitUnix(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(time.Unix(n, 0)); d < 0 || d > time.Minute {
		t.Errorf("last commit time is %v ago", d)
	}
}
