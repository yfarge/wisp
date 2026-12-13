package api

import (
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-task/task"
)

// GET /v1/tasks/{ref} resolves its target before Gather reads the Items.
// A task or a worktree removed in between is not found, as Resolve says
// when it finds none.
func TestInfoOfATargetRemovedBeforeTheGather(t *testing.T) {
	items := []view.Item{{ID: "t1", Name: "P", Repos: []view.RepoRow{{ID: "w1", Repo: "backend"}}}}
	p := &task.Task{ID: "t1", Name: "P"}
	cases := map[string]struct {
		target task.Target
		want   string
	}{
		"the task":   {task.Target{Task: &task.Task{ID: "t2", Name: "Q"}}, "no task called Q"},
		"a worktree": {task.Target{Task: p, Worktree: &task.Worktree{ID: "w2", TaskID: "t1", TaskName: "P", RepoName: "frontend"}}, "P has no frontend worktree"},
	}
	for name, c := range cases {
		if _, err := infoItem(items, c.target); errs.CodeOf(err) != errs.NotFound || err == nil || err.Error() != c.want {
			t.Errorf("%s removed: %v, want not_found %q", name, err, c.want)
		}
	}

	it, err := infoItem(items, task.Target{Task: p, Worktree: &task.Worktree{ID: "w1", TaskID: "t1", TaskName: "P", RepoName: "backend"}})
	if err != nil || it.ID != "t1" {
		t.Errorf("P/backend: %+v, %v; want P's Item", it, err)
	}
	if it, err := infoItem(items, task.Target{Task: p}); err != nil || it.ID != "t1" {
		t.Errorf("P: %+v, %v; want P's Item", it, err)
	}
}
