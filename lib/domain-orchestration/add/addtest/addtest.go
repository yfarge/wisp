// Package addtest is for tests only: it records worktrees in tasks as wisp
// add's records step does, with the new task's session and as the caller
// given, for the tests of several packages. tasktest does the same without
// the session, as you.
package addtest

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Record records w in the task named by its name, with folder as the
// task's folder, as wisp add's records step does, in one transaction:
// task.CreateRecords as by, with by's scope, and the new task's session.
// checked is the task by was allowed to add to, "" for a new task; for
// you, "" joins the task of that name when there is one, as wisp add finds
// it. It fills in w.ID, TaskID, TaskName, Folder, InTask and AddedBy.
func Record(st *sqlite.Store, w *task.Worktree, folder string, by actor.Actor, checked task.ID) error {
	if checked == "" && by.Kind == actor.User {
		t, err := task.FindTask(st, w.Name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			checked = t.ID
		}
	}
	r := task.NewRecords{TaskID: checked, Name: w.Name, Folder: folder, CreatedAt: w.CreatedAt, Checked: checked}
	if r.TaskID == "" {
		r.TaskID = qid.NewOf[qid.Task](w.CreatedAt)
	}
	if by.Kind == actor.Agent {
		r.Parent = task.ID(by.TaskID)
		if by.TaskID != "" {
			scope, err := subtasks.Scope(st.DB, task.ID(by.TaskID))
			if err != nil {
				return err
			}
			by.Scope = scope
		}
	}
	w.ID = worktree.NewID(w.CreatedAt)
	row := w.WorktreeRow()
	r.Worktrees = []worktree.Worktree{row}
	ctx := actor.With(context.Background(), by)
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	made, err := task.CreateRecords(ctx, tx, r)
	if err != nil {
		return err
	}
	if made {
		if err := session.CreateRecord(ctx, tx, r.TaskID.Qid(), w.Name); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.TaskID, w.TaskName, w.Folder, w.InTask = r.TaskID, w.Name, folder, true
	w.AddedBy = worktree.AddedBy{Kind: by.Kind}
	if by.Kind == actor.Agent {
		w.AddedBy = worktree.AddedBy{Kind: by.Kind, TaskID: by.TaskID, Pane: by.Pane}
	}
	return nil
}

// Worktree records a worktree of repo in the task called name, in a
// folder of its own, added by you.
func Worktree(t testing.TB, st *sqlite.Store, repo, name string) *task.Worktree {
	t.Helper()
	return WorktreeBy(t, st, repo, name, actor.Actor{Kind: actor.User})
}

// WorktreeBy is Worktree, added by by.
func WorktreeBy(t testing.TB, st *sqlite.Store, repo, name string, by actor.Actor) *task.Worktree {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tasks", name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
	if err := Record(st, w, dir, by, ""); err != nil {
		t.Fatal(err)
	}
	return w
}
