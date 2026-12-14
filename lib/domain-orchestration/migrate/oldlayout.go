package migrate

import (
	"fmt"

	"wisp/lib/domain-session/session"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// SaveOldLayout records a worktree from the old layout in one
// transaction: its own task, named repo/name with the worktree as its
// folder (task), the worktree (worktree), its member row (taskmembers),
// and the task's session, named repo/name and stopped when the worktree is
// archived (session). It fills in w.ID, TaskID, TaskName and Folder.
// task.Import and task.Adopt save through it: wispd's import of the old
// JSON records as it starts, and wisp import's.
func SaveOldLayout(st *sqlite.Store) func(*task.Worktree) error {
	return func(w *task.Worktree) error {
		tx, err := st.DB.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		// Before the task, whose name repo/name would clash first.
		if taken, err := worktree.Recorded(tx, w.Repo, w.Name); err != nil {
			return err
		} else if taken {
			return fmt.Errorf("worktree '%s' already exists", w.Qualified())
		}
		taskID, err := task.Create(tx, w.Qualified(), w.Path, w.CreatedAt)
		if err != nil {
			return err
		}
		row := w.WorktreeRow()
		if err := worktree.Insert(tx, &row); err != nil {
			return err
		}
		if err := taskmembers.Add(tx, taskID, row.ID); err != nil {
			return err
		}
		id, err := session.Create(tx, taskID.Qid(), w.Qualified())
		if err != nil {
			return err
		}
		if err := session.SetStopped(tx, id, w.Archived); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		w.ID, w.TaskID, w.TaskName, w.Folder = row.ID, taskID, w.Qualified(), w.Path
		return nil
	}
}
