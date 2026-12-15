package command

import (
	"testing"

	"wisp/lib/domain-orchestration/add/addtest"
)

// Archiving a task touches only its own worktrees: its sub tasks keep
// theirs, and their parent.
func TestArchivingAParentLeavesItsSubTasks(t *testing.T) {
	st := openTestStore(t)
	p := addtest.Worktree(t, st, "backend", "P")
	c := addtest.WorktreeBy(t, st, "backend", "C", agentOf(p))
	if err := setTaskArchived(st, p.TaskID, true); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM worktree WHERE id = ? AND archived = 0`, c.ID); n != 1 {
		t.Error("archiving P archived C's worktree")
	}
	if got := parentOf(t, st, c.TaskID); got != string(p.TaskID) {
		t.Errorf("C's parent after archiving P = %q, want P's, %q", got, p.TaskID)
	}
}
