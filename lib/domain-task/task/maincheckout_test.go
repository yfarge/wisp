package task_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/git/gittest"
)

// A worktree deleted by hand has no folder to ask git from: its repo's
// main checkout is found from the folder the command runs in, when that
// is the repo's, else from another of the repo's worktrees still there.
func TestMainCheckoutOfAWorktreeWhoseFolderIsGone(t *testing.T) {
	st := testStore(t)
	_, clone, _ := gittest.RemoteRepos(t)
	clone, _ = filepath.EvalSymlinks(clone)
	ctx := context.Background()
	name := repo.Of(ctx, clone)
	tasks := t.TempDir()
	gone := mustAdd(t, st, &task.Worktree{Name: "a", Repo: name, RepoName: "backend", Path: filepath.Join(tasks, "a", "backend")}, filepath.Join(tasks, "a"))
	elsewhere := t.TempDir()

	if got := task.MainCheckoutOf(ctx, st, gone, clone); got != clone {
		t.Errorf("from the repo = %q, want %q", got, clone)
	}
	if got := task.MainCheckoutOf(ctx, st, gone, elsewhere); got != "" {
		t.Errorf("from elsewhere, with no other worktree = %q, want none", got)
	}
	other := filepath.Join(tasks, "b", "backend")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "b", other)
	mustAdd(t, st, &task.Worktree{Name: "b", Repo: name, RepoName: "backend", Path: other}, filepath.Join(tasks, "b"))
	if got := task.MainCheckoutOf(ctx, st, gone, elsewhere); got != clone {
		t.Errorf("from elsewhere, with b's worktree there = %q, want %q", got, clone)
	}
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	keyed := mustAdd(t, st, &task.Worktree{Name: "c", Repo: clone, RepoName: "backend", Path: filepath.Join(tasks, "c", "backend")}, filepath.Join(tasks, "c"))
	if got := task.MainCheckoutOf(ctx, st, keyed, elsewhere); got != clone {
		t.Errorf("a repo with no origin, keyed by its folder = %q, want %q", got, clone)
	}
}
