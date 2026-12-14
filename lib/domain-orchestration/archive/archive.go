package archive

import (
	"context"
	"encoding/json"
	"fmt"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Name and Version are the workflow's, as runs store them.
const (
	Name    = "archive"
	Version = 1
)

// Input is the task an archive stops: its id, its name, and the name of
// its session, the one tagged with its id when wisp archive planned the
// run, else the task's name. Every step reads it from the run
// (activity.Call.Input).
type Input struct {
	TaskID  task.ID `json:"task_id"`
	Task    string  `json:"task"`
	Session string  `json:"session"`
}

// steps are what the archive's activities do outside its records and
// tmux: the session's snapshot, and reading whether the task is still
// archived. Each checks the policy first, as the caller ctx carries, and
// refuses with no caller. Tests stand in for them.
type steps struct {
	// CaptureSnapshot saves the task's running session, so wisp resume
	// can rebuild it as it was.
	CaptureSnapshot func(ctx context.Context, taskID task.ID) error
	// Archived reports whether every worktree of the task is archived:
	// false once wisp resume brought it back, which doesn't take the
	// task's lock. An error is "can't tell", never "archived".
	Archived func(ctx context.Context, taskID task.ID) (bool, error)
}

// Plan is the same three steps for every archive: archive the task's
// worktrees, snapshot its session, and stop it, the pivot. Until the stop
// a failure or a cancel undoes it: the task is no longer archived, unless
// it was before. Its steps have no args: each reads the run's Input.
func Plan() run.Plan {
	var p run.Plan
	for _, name := range []string{"archive", "snapshot", "stop"} {
		p.Steps = append(p.Steps, run.Step{Name: name})
	}
	p.Pivot = "stop"
	return p
}

// workflow is archive, with s for its steps.
func workflow(s steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"archive":  archive(),
		"snapshot": snapshot(s),
		"stop":     stop(s),
	}}
}

// Each activity's Do checks the policy first, as the run's caller: every
// key the run needs (mayArchive), so an archive its caller may not finish
// is refused at its first step, before anything changes. The services
// each Do calls check their own key again.

func inputOf(c activity.Call) (Input, error) {
	var in Input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading an archive's input: %w", err)
	}
	return in, nil
}

// mayArchive checks, as ctx's caller, every key the archive's services
// check: task/archive and session/stop on the task.
func mayArchive(ctx context.Context, in Input) error {
	f := check.Facts{Task: string(in.TaskID)}
	if err := check.Check(ctx, "task", "archive", f); err != nil {
		return err
	}
	return check.Check(ctx, "session", "stop", f)
}

// unknown is a probe's Unknown, with what it found: a run that parks on
// it says so.
func unknown(format string, a ...any) (probe.Outcome, error) {
	return probe.Unknown, fmt.Errorf(format, a...)
}

// archiveOutput says whether every worktree of the task was archived
// before archive ran: its undo then leaves the task archived.
type archiveOutput struct {
	WasArchived bool `json:"was_archived,omitempty"`
}

// archive archives every worktree of the task (task.SetArchivedIn) and
// records task_archived, in the run's transaction. Its undo brings the
// task back, unless it was archived before.
func archive() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := inputOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayArchive(ctx, in); err != nil {
				return nil, err
			}
			was, err := archivedIn(c.Tx, in.TaskID)
			if err != nil {
				return nil, err
			}
			if err := task.SetArchivedIn(ctx, c.Tx, in.TaskID, true); err != nil {
				return nil, err
			}
			if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.TaskArchived, Task: in.Task, TaskID: in.TaskID.Qid()}); err != nil {
				return nil, err
			}
			return archiveOutput{WasArchived: was}, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			in, err := inputOf(c)
			if err != nil {
				return err
			}
			if err := mayArchive(ctx, in); err != nil {
				return err
			}
			var out archiveOutput
			if err := json.Unmarshal(c.Outputs["archive"], &out); err != nil {
				return errs.New(errs.Internal, "reading archive's output: %w", err)
			}
			if out.WasArchived {
				return nil
			}
			return task.SetArchivedIn(ctx, c.Tx, in.TaskID, false)
		},
	}
}

// archivedIn reports, in tx, whether every worktree of the task is
// archived (task.Archived).
func archivedIn(tx sqlite.Tx, id task.ID) (bool, error) {
	ids, err := members.WorktreesOf(tx, id)
	if err != nil {
		return false, err
	}
	rows, err := worktree.ForIDs(tx, ids)
	if err != nil {
		return false, err
	}
	var ws []worktree.Worktree
	for _, w := range rows {
		ws = append(ws, w)
	}
	return task.Archived(ws), nil
}

// snapshot saves the task's session (steps.CaptureSnapshot) while the one
// tagged with its id runs; with none running, the snapshot the task has
// is of the session as it last ran, and stays. A tmux error is its error,
// never "none running". Unchecked and best effort (preflight finding 29):
// a snapshot is safe to take again, and wisp archive has always stopped
// the session when it couldn't take one. Nothing to undo: it describes
// the session, which runs on.
func snapshot(s steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := inputOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayArchive(ctx, in); err != nil {
				return nil, err
			}
			tagged, err := session.FindTagged(in.TaskID.Qid())
			if err != nil || tagged == "" {
				return nil, err
			}
			return nil, s.CaptureSnapshot(ctx, in.TaskID)
		},
	}
}

// stop ends the task's session, the one tagged with its id, under
// whatever name it has now, and every agent in it. Every terminal showing
// the session is switched to another first, so none is left detached
// (session.SwitchAwayAndStop): wisp archive from inside the session
// leaves the run to wispd, which moves its terminal. A tmux error is its
// error, never "none running". The pivot, and the last step: there is
// nothing after it to finish. Its probe: no session tagged with the
// task's id runs (session.IsRunning).
//
// It first checks that the task is still archived (steps.Archived): the
// task may have come back since archive ran, outside the run's lock (a
// session started in tmux by hand, or a store written by a build from
// before wisp resume took the lock), and its session is then yours. That is a
// conflict, and the run is undone, leaving the session running and every
// terminal where it was.
func stop(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			in, err := inputOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayArchive(ctx, in); err != nil {
				return nil, err
			}
			archived, err := s.Archived(ctx, in.TaskID)
			if err != nil {
				return nil, err
			}
			if !archived {
				return nil, errs.New(errs.Conflict, "%s was resumed while it was being archived", in.Task)
			}
			tagged, err := session.FindTagged(in.TaskID.Qid())
			if err != nil {
				return nil, err
			}
			if tagged == "" {
				return nil, session.Stop(ctx, in.TaskID.Qid())
			}
			_, err = session.SwitchAwayAndStop(ctx, in.TaskID.Qid(), tagged)
			return nil, err
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			in, err := inputOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			key := in.TaskID.Qid()
			if _, err := session.FindTagged(key); err != nil {
				return unknown("couldn't tell whether %s runs: %v", in.Session, err)
			}
			switch session.IsRunning(key, in.Session) {
			case probe.Happened:
				return probe.NotHappened, nil // stopping it again is safe
			case probe.NotHappened:
				return probe.Happened, nil
			}
			if _, err := session.Running(); err != nil {
				return unknown("couldn't tell whether %s runs: %v", in.Session, err)
			}
			return unknown("a session named %s runs, but it isn't tagged with %s's id", in.Session, in.Task)
		},
	}
}
