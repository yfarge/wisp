package command

import "testing"

// Archiving a task touches only its own worktrees: its sub tasks keep
// theirs, and their parent.
func TestArchivingAParentLeavesItsSubTasks(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	c := addTaskWorktreeBy(t, st, "backend", "C", agentOf(p))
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
