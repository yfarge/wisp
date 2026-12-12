package command

import (
	"testing"

	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-platform-workflow/run"
)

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

// An archive meeting an archive of the task cut short in its undo
// finishes that undo, which leaves the task as it was, then archives the
// task with a run of its own: the undone run archived nothing.
func TestArchiveMeetingAnArchiveCutShortInItsUndoStartsItsOwn(t *testing.T) {
	st, cfg := storeAndConfig(t)
	w := addTaskIn(t, st, cfg, "ENG-1")
	held := undoingRun(t, st, cfg, run.Begin{Workflow: archive.Name, Plan: archive.Plan(), LockKey: string(w.TaskID),
		TaskID: w.TaskID.Qid(), Task: "ENG-1", Input: archive.Input{TaskID: w.TaskID, Task: "ENG-1", Session: "ENG-1"}})
	finishInThisProcess(t, st, cfg)

	var done bool
	var err error
	stderrOf(t, func() { _, _, done, err = settledArchive(st, cfg, "ENG-1") })
	if err != nil || done {
		t.Fatalf("settledArchive = done %v, %v; want the undone run counted as not done, and no error", done, err)
	}
	if got, err := run.Get(st.DB, held.ID); err != nil || got.State != run.Cancelled {
		t.Errorf("the held run is %s, %v; want cancelled", got.State, err)
	}
}
