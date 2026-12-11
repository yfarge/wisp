package command

import (
	"fmt"

	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const archiveUsage = "usage: wisp archive [<task>]"

// RunArchive is `wisp archive [<task>]`: it saves the session's snapshot
// and stops it, keeping the worktrees, the records, the databases and the
// number. The task is hidden from the default list; wisp resume brings it
// back, agents and all.
func RunArchive(args []string) error {
	if len(args) > 1 {
		return errs.UsageText(archiveUsage)
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, err := lookupChange(st, cfg, name)
	if err != nil {
		return err
	}
	if err := refuseAgent(currentActor(st), "task", "archive", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	if t.Worktree != nil {
		return errs.New(errs.Usage, "a task is archived whole; wisp archive %s archives it", t.Task.Name)
	}
	w := t.Members[0]
	session := w.SessionName()

	if err := setTaskArchived(st, w.TaskID, true); err != nil {
		return err
	}
	recordEvent(st, currentActor(st), eventlog.Event{Kind: eventlog.TaskArchived, Task: session, TaskID: w.TaskID.Qid()})
	if tmux.SessionExists(session) {
		captureSnapshots(st, processes())
		if tmux.CurrentSession() == session {
			if err := tmux.SwitchToLast(""); err != nil {
				return errs.New(errs.Internal, "archived, but couldn't switch away to stop the session: %w", err)
			}
		}
		fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", session, session)
		// Last: from inside the session, this process stops with it.
		return tmux.KillSession(session)
	}
	fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", session, session)
	return nil
}

// setTaskArchived archives or brings back every worktree of a task, in one
// transaction.
func setTaskArchived(st *sqlite.Store, taskID task.ID, archived bool) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.SetArchived(tx, ids, archived); err != nil {
		return err
	}
	return tx.Commit()
}
