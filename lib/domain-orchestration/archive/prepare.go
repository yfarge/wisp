package archive

import (
	"context"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// Usage is wisp archive's usage line.
const Usage = "usage: wisp archive [<task>]"

// Request is a wisp archive as its caller asked for it: the task to
// archive, "" for the one the caller's folder, or else its tmux session,
// is in.
type Request struct {
	Ref string
}

// Prepared is what Prepare planned: the run to start. InOwnSession is an
// archive from inside the session it stops: its caller leaves the run to
// wispd rather than watch it, or it would die with its session partway
// through. The run's stop switches its terminal away first.
type Prepared struct {
	Begin        run.Begin
	InOwnSession bool
}

// Prepare is wisp archive's checks and plan, for ctx's caller in the
// folder cwd, with ctx's environment (stdio.Env) its terminal's: what
// req.Ref names (a task is archived whole; a record of the old layout is
// refused), task/archive as the caller asks it, and a run that holds the
// task (run.Held: parked, the parked error; else busy). A running session
// of the task's name with no tag, as sessions made before they were
// tagged have, is tagged with the task's id (session.TagIfUntagged): the
// run's stop stops only the tagged session. That is all it changes
// before the run.
//
// From a pane of the session the archive stops, it is in its own
// session; with no other session for the terminal to switch to, it is
// refused.
func Prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	pane := session.CallerOf(ctx)
	t, err := task.ResolveChange(st, cfg.Task.TasksDir, req.Ref, cwd, pane.Session)
	if err != nil {
		return Prepared{}, err
	}
	if err := check.Check(ctx, "task", "archive", check.Facts{Task: string(t.Task.ID)}); err != nil {
		return Prepared{}, err
	}
	if t.Worktree != nil {
		return Prepared{}, errs.New(errs.Usage, "a task is archived whole; wisp archive %s archives it", t.Task.Name)
	}
	if err := run.Held(st.DB, t.Task.ID.Qid()); err != nil {
		return Prepared{}, err
	}
	in := Input{TaskID: t.Task.ID, Task: t.Task.Name, Session: t.Members[0].SessionName()}
	running := session.RunningOf(in.TaskID.Qid(), in.Session)
	if running != "" {
		if pane.Session == running && !session.AnotherRuns(running) {
			return Prepared{}, errs.New(errs.Internal, "couldn't switch away to stop the session: no other tmux session to switch to")
		}
		if err := session.TagIfUntagged(running, in.TaskID.Qid()); err != nil {
			return Prepared{}, err
		}
		in.Session = running
	}
	return Prepared{
		Begin: run.Begin{Workflow: Name, Plan: Plan(), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(),
			Task: in.Task, Input: in},
		InOwnSession: running != "" && pane.Session == running,
	}, nil
}
