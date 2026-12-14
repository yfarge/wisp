package migrate

import (
	"context"
	"fmt"
	"slices"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
)

// Request is one task wisp migrate moves: the task, and wisp migrate's
// --name flags, which may give it its new name.
type Request struct {
	Task  task.ID
	Names []string
}

// Line is a line wisp migrate says, on stdout or else stderr.
type Line struct {
	Text   string
	Stdout bool
}

// Prepared is a task's move as Prepare planned it: the run to begin, or
// Resume, the run a migrate cut short going forward, to finish, or
// Follow, the task's migrate run under way, to follow to its end; the
// lines to say once the run completes (After); and InOwnSession, a move
// of the task whose session the caller runs in, which stop switches the
// caller's terminal away from.
type Prepared struct {
	Begin        run.Begin
	Resume       run.ID
	Follow       run.ID
	Lines        []Line
	After        []Line
	InOwnSession bool
}

// CutShortError is a check before a task's move that failed (Err), when
// the run a migrate cut short (Run) did something a cancel undoes: the
// caller cancels Run, so the task is as it was before it, and fails with
// Err. A run with nothing to undo stays parked, with the name it moves
// under, for the next wisp migrate.
type CutShortError struct {
	Err error
	Run run.Run
}

func (e *CutShortError) Error() string { return e.Err.Error() }
func (e *CutShortError) Unwrap() error { return e.Err }

// Prepare checks and plans one task's move, as ctx's caller, with ctx's
// environment, the caller's, for the session it runs in: task/migrate
// refuses every agent. It plans every move (PlanMoves), as wisp migrate
// does, and takes req.Task's. A task whose migrate run is under way
// (Deps.Going), forward or undoing, is that run's to Follow: nothing is
// checked, started or undone. Any other skipped now, or whose undo is
// under way, is a conflict saying why. Before a run that hasn't moved the
// records it checks what the workflow can't (ready); a check that fails
// is a *CutShortError when the run cut short has something to undo
// (undoable). Each Claude Code you started yourself in the task's folder
// gets a line on stdout: it isn't wisp's to resume. For your own task
// the lines come first, as it goes on unwatched; for any other once its
// run completes. Your own task's running session, with no other session
// for your terminal to switch to, can't be stopped: its move is refused.
func Prepare(ctx context.Context, d Deps, req Request) (Prepared, error) {
	if err := check.CheckWhy(ctx, check.Migrate, string(req.Task)); err != nil {
		return Prepared{}, err
	}
	moves, err := PlanMoves(ctx, d, req.Names)
	if err != nil {
		return Prepared{}, err
	}
	i := slices.IndexFunc(moves.Steps, func(s Step) bool { return s.TaskID == req.Task })
	if i < 0 {
		return Prepared{}, errs.New(errs.NotFound, "task %s has nothing to migrate", req.Task.DisplayID())
	}
	s := moves.Steps[i]
	switch {
	case s.Going != nil:
		return Prepared{Follow: s.Going.ID}, nil
	case s.Skip != "":
		return Prepared{}, errs.New(errs.Conflict, "%s", s.Skip)
	case s.Undoing != "":
		return Prepared{}, errs.New(errs.Conflict, "its migrate run %[1]s is being undone, and the undo didn't finish: wisp workflow show %[1]s", s.Undoing)
	}
	var p Prepared
	sessionRan := false
	if !s.Finish {
		name, err := ready(ctx, d.Store, s)
		if err != nil {
			if s.Run != nil && undoable(*s.Run) {
				return Prepared{}, &CutShortError{Err: err, Run: *s.Run}
			}
			return Prepared{}, err
		}
		sessionRan = name != ""
		if s.Own && name != "" && !session.AnotherRuns(name) {
			return Prepared{}, errs.New(errs.Internal, "couldn't switch away from %s to move it (no other tmux session to switch to); "+
				"run wisp migrate from outside it", s.OldName)
		}
		var lines []Line
		for _, pid := range handStarted(d.procs(), s.From, name) {
			lines = append(lines, Line{Stdout: true, Text: fmt.Sprintf("wisp: a Claude Code you started yourself runs in %s (pid %d); "+
				"it isn't wisp's to resume: restart it in %s", s.From, pid, s.Folder)})
		}
		if s.Own {
			p.Lines, p.InOwnSession = lines, true
		} else {
			p.After = lines
		}
	}
	if s.Run != nil {
		p.Resume = s.Run.ID
		return p, nil
	}
	first := s.worktrees[0]
	p.Begin = run.Begin{Workflow: Name, Plan: Plan(), LockKey: string(first.TaskID), TaskID: first.TaskID.Qid(),
		Task: first.TaskName, Input: Input{TaskID: first.TaskID, Name: s.Task, SessionRan: sessionRan}}
	return p, nil
}

// Undoing lists the migrate runs whose undo is under way, cancelled and
// then cut short or parked partway, by their task's name: wisp migrate
// --yes finishes each first.
func Undoing(d Deps) ([]run.Run, error) {
	unfinished, err := run.Unfinished(d.Store.DB)
	if err != nil {
		return nil, err
	}
	var undoing []run.Run
	for _, r := range unfinished {
		if r.Workflow == Name && r.Undo {
			undoing = append(undoing, r)
		}
	}
	slices.SortFunc(undoing, func(a, b run.Run) int {
		switch {
		case a.Task < b.Task:
			return -1
		case a.Task > b.Task:
			return 1
		}
		return 0
	})
	return undoing, nil
}
