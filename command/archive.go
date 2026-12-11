package command

import (
	"fmt"
	"os"

	"wisp/lib/common/qid"
	eventlog "wisp/lib/domain-platform-events/log"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// RunArchive is `wisp archive [<task>]`: it saves the session's snapshot
// and stops it, keeping the worktrees, the records, the databases and the
// number. The task is hidden from the default list; wisp resume brings it
// back, agents and all.
func RunArchive(args []string) {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: wisp archive [<task>]")
		os.Exit(1)
	}
	refuseAgent("task", "archive")
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	st := openStore()
	defer st.Close()
	t := mustChange(st, loadConfig(), name)
	if t.Worktree != nil {
		fatal("a task is archived whole; wisp archive %s archives it", t.Task.Name)
	}
	w := t.Members[0]
	session := w.SessionName()

	if err := setTaskArchived(st, w.TaskID, true); err != nil {
		fatal("%v", err)
	}
	recordEvent(st, currentActor(st), eventlog.Event{Kind: eventlog.TaskArchived, Task: session, TaskID: w.TaskID})
	if tmux.SessionExists(session) {
		captureSnapshots(st, processes())
		if tmux.CurrentSession() == session {
			if err := tmux.SwitchToLast(""); err != nil {
				fatal("archived, but couldn't switch away to stop the session: %v", err)
			}
		}
		fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", session, session)
		// Last: from inside the session, this process stops with it.
		if err := tmux.KillSession(session); err != nil {
			fatal("%v", err)
		}
		return
	}
	fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", session, session)
}

// setTaskArchived archives or brings back every worktree of a task, in one
// transaction.
func setTaskArchived(st *sqlite.Store, taskID string, archived bool) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.SetArchived(tx, qid.OfAll[qid.Worktree](ids), archived); err != nil {
		return err
	}
	return tx.Commit()
}
