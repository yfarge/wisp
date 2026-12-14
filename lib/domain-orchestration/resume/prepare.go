package resume

import (
	"context"
	"os"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Usage is wisp resume's usage line.
const Usage = "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]"

// Request is a wisp resume as its caller asked for it: the task to
// resume, "" for the one the caller's folder, or else its tmux session,
// is in. Restore is a task wisp resume --all restores, which its plan
// found (restore.PlanOf).
type Request struct {
	Ref     string
	Restore bool
}

// Prepared is what Prepare planned: the run to start, and the session
// its caller attaches to once it completes. NoRun is a task to restore
// that has nothing to run.
type Prepared struct {
	Begin  run.Begin
	Attach string
	NoRun  bool
}

// Prepare is wisp resume's checks and plan, for ctx's caller in the
// folder cwd, with ctx's environment (stdio.Env) its terminal's: what
// req.Ref names (a task is resumed whole; a record of the old layout is
// refused), task/resume as the caller asks it, the task's worktrees,
// each of which must still exist, and then a run that holds the task
// (run.Held: parked, the parked error; else busy, which wispd meets). A
// task to restore (req.Restore) that is archived, or whose session runs
// by now, has nothing to run. It changes nothing.
func Prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	pane := session.CallerOf(ctx)
	t, err := task.ResolveChange(st, cfg.Task.TasksDir, req.Ref, cwd, pane.Session)
	if err != nil {
		return Prepared{}, err
	}
	id := t.Task.ID
	if err := check.Check(ctx, "task", "resume", check.Facts{Task: string(id)}); err != nil {
		return Prepared{}, err
	}
	if gone := GoneWorktrees(t.Members); gone != "" {
		return Prepared{}, errs.New(errs.NotFound, "the worktree of %s no longer exists", gone)
	}
	name := sessionOf(t.Members[0])
	if req.Restore && (task.Archived(rows(t.Members)) || tmux.SessionExists(name)) {
		return Prepared{NoRun: true}, nil
	}
	if err := run.Held(st.DB, id.Qid()); err != nil {
		return Prepared{}, err
	}
	in := Input{TaskID: id, Task: t.Task.Name, Session: name}
	return Prepared{
		Begin:  run.Begin{Workflow: Name, Plan: Plan(), LockKey: string(id), TaskID: id.Qid(), Task: in.Task, Input: in},
		Attach: name,
	}, nil
}

// sessionOf is the name of w's task's session: the one tagged with its
// id, which you may have renamed in tmux, else the task's.
func sessionOf(w *task.Worktree) string {
	if renamed := session.Tagged(w.TaskID.Qid()); renamed != "" {
		return renamed
	}
	return w.SessionName()
}

// GoneWorktrees names the worktrees whose folder is gone, "" for none.
func GoneWorktrees(members []*task.Worktree) string {
	var gone []string
	for _, m := range members {
		if _, err := os.Stat(m.Path); err != nil {
			gone = append(gone, m.Qualified())
		}
	}
	return strings.Join(gone, ", ")
}

// rows is each worktree's own record, as task.Archived takes it.
func rows(ws []*task.Worktree) []worktree.Worktree {
	out := make([]worktree.Worktree, len(ws))
	for i, w := range ws {
		out[i] = w.WorktreeRow()
	}
	return out
}
