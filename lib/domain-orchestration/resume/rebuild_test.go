package resume

import (
	"testing"

	"wisp/lib/domain-task/task"
)

func TestWindowsOfARepoInATask(t *testing.T) {
	b := &task.Worktree{Name: "feat-x", RepoName: "backend", Path: "/wt/feat-x/backend", Folder: "/wt/feat-x", TaskName: "feat-x", InTask: true}
	f := &task.Worktree{Name: "feat-x", RepoName: "frontend", Path: "/wt/feat-x/frontend", Folder: "/wt/feat-x", TaskName: "feat-x", InTask: true}
	m := []*task.Worktree{b, f}
	member, base := windowOwner("frontend:server", m)
	if member != m[1] || base != "server" {
		t.Errorf("frontend:server → %v, %q", member, base)
	}
	member, base = windowOwner("claude", m)
	if member != nil || base != "claude" {
		t.Errorf("claude → %v, %q", member, base)
	}
}
