package rename

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/probe"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

// Each activity's Do and Undo checks task/rename first, as the run's
// caller (begin): an agent may rename a sub task of its own, and nothing
// else, so an agent's rename of another task is refused at move, before
// anything changes. The services each calls check task/rename again.
// Before the pivot, move's undo puts the folder back and tells git;
// repair has none of its own.

// begin reads the run's input and checks task/rename on its task, as
// ctx's caller.
func begin(ctx context.Context, c activity.Call) (Input, error) {
	in, err := inputOf(c)
	if err != nil {
		return in, err
	}
	return in, check.CheckWhy(ctx, check.Rename, string(in.TaskID))
}

// inputOf reads the run's input, for a probe, which changes nothing and
// so checks nothing.
func inputOf(c activity.Call) (Input, error) {
	var in Input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading a rename's input: %w", err)
	}
	return in, nil
}

// unknown is a probe's Unknown, with what it found: a run that parks on
// it says so.
func unknown(format string, a ...any) (probe.Outcome, error) {
	return probe.Unknown, fmt.Errorf(format, a...)
}

// stopped is a conflict when the task's session runs: tagged with its
// id, or named as it is now. wisp rename checked it was stopped; one
// started since holds the old paths, so the folder doesn't move from
// under it. A tmux error is its error.
func stopped(in Input) error {
	name, err := session.FindTagged(in.TaskID.Qid())
	if err != nil {
		return err
	}
	if name == "" {
		running, err := session.Running()
		if err != nil {
			return err
		}
		if _, ok := running[in.oldSession()]; ok {
			name = in.oldSession()
		}
	}
	if name == "" {
		return nil
	}
	return errs.New(errs.Conflict, "%s is running, and its agents and servers hold the old paths. Stop it first with wisp archive %s; wisp resume %s brings it back after the rename",
		name, in.OldName, in.NewName)
}

// moveOutput is whether move moved the folder: false when it wasn't
// there to move.
type moveOutput struct {
	Moved bool `json:"moved"`
}

// gitMoves are in's moves of git worktrees, which worktree.MovedHere can check.
func (in Input) gitMoves() []worktree.Move {
	var moves []worktree.Move
	for _, mv := range in.Moves {
		if mv.RepoDir != "" {
			moves = append(moves, worktree.Move{From: mv.From, To: mv.To})
		}
	}
	return moves
}

// move renames the task's folder to its new place beside it
// (task.MoveFolder), never over what is there, and never to another disk.
// It is a conflict when the task's session runs (stopped). A folder not
// there, as for records whose folder was never made, isn't moved.
//
// Its probe: the old folder there and the new one not, or neither →
// NotHappened; the new one there, the task's own (worktree.MovedHere) →
// Happened; anything else is Unknown, saying whether the new folder
// isn't the task's or wisp can't tell. Its undo moves the folder back and
// tells git (worktree.Repair); a folder back already, git is told still,
// as it may have the worktrees at the new place.
func move() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			if err := stopped(in); err != nil {
				return nil, err
			}
			moved, err := task.MoveFolder(ctx, check.Rename, in.TaskID, in.OldFolder, in.NewFolder)
			if err != nil {
				return nil, otherDisk(err)
			}
			return moveOutput{Moved: moved}, nil
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			from, ferr := worktree.Lexists(in.OldFolder)
			to, terr := worktree.Lexists(in.NewFolder)
			if ferr != nil || terr != nil {
				return unknown("couldn't tell whether %s or %s is there: %v", in.OldFolder, in.NewFolder, errors.Join(ferr, terr))
			}
			switch {
			case !to:
				return probe.NotHappened, nil // moved nothing yet, or nothing to move
			case from:
				return unknown("both %s and %s are there, and wisp can't tell which is the task's", in.OldFolder, in.NewFolder)
			}
			here, err := worktree.MovedHere(in.gitMoves())
			switch {
			case err != nil:
				return unknown("couldn't tell whether %s is the task's folder moved from %s: %v", in.NewFolder, in.OldFolder, err)
			case here == probe.NotHappened:
				return unknown("%s is there, and isn't the task's folder moved from %s", in.NewFolder, in.OldFolder)
			case here == probe.Unknown:
				return unknown("wisp can't tell whether %s is the task's folder moved from %s: it holds none of the task's git worktrees to check", in.NewFolder, in.OldFolder)
			}
			return probe.Happened, nil
		},
		Undo: func(ctx context.Context, call activity.Call) error {
			in, err := begin(ctx, call)
			if err != nil {
				return err
			}
			var out moveOutput
			if raw := call.Outputs["move"]; len(raw) > 0 && string(raw) != "null" {
				if err := json.Unmarshal(raw, &out); err != nil {
					return errs.New(errs.Internal, "reading move's output: %w", err)
				}
				if !out.Moved {
					return nil
				}
			}
			from, err := worktree.Lexists(in.OldFolder)
			if err != nil {
				return err
			}
			to, err := worktree.Lexists(in.NewFolder)
			switch {
			case err != nil:
				return err
			case from && !to:
				// Moved back already, by hand or by an undo cut short
				// before it told git: git is told below.
			case from:
				return errs.New(errs.Conflict, "%s is there again; wisp won't move %s back over it", in.OldFolder, in.NewFolder)
			case !to:
				return errs.New(errs.Conflict, "%s is gone; wisp can't move it back to %s", in.NewFolder, in.OldFolder)
			default:
				if _, err := task.MoveFolder(ctx, check.Rename, in.TaskID, in.NewFolder, in.OldFolder); err != nil {
					return err
				}
			}
			for _, mv := range in.Moves {
				if mv.RepoDir == "" {
					continue
				}
				// The folder is back either way: a link git can't mend
				// now is what git worktree repair mends later.
				if err := worktree.Repair(ctx, check.Rename, in.TaskID.Qid(), mv.To, mv.From); err != nil {
					fmt.Fprintf(call.Out, "wisp: %v; git worktree repair %s, in its repo, tells git where it is\n", err, mv.From)
				}
			}
			return nil
		},
	}
}

// repair tells git where each of the task's worktrees is now
// (worktree.Repair). Its probe: git has each at its new place
// (worktree.LinkedAt). It has no undo: move's undo tells git again.
func repair() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			for _, mv := range in.Moves {
				if mv.RepoDir == "" {
					continue
				}
				if err := worktree.Repair(ctx, check.Rename, in.TaskID.Qid(), mv.From, mv.To); err != nil {
					return nil, err
				}
			}
			return nil, nil
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			for _, mv := range in.Moves {
				if mv.RepoDir == "" {
					continue
				}
				switch linked, err := worktree.Linked(mv.To); {
				case err != nil:
					return unknown("couldn't tell whether %s is a worktree: %v", mv.To, err)
				case !linked:
					continue // gone, or a folder git doesn't know: Repair leaves it
				}
				switch worktree.LinkedAt(mv.To) {
				case probe.Unknown:
					return unknown("couldn't tell whether git has %s where it is", mv.To)
				case probe.NotHappened:
					return probe.NotHappened, nil
				}
			}
			return probe.Happened, nil
		},
	}
}

// records, the pivot, renames the task's records in the run's
// transaction, each through its owner's service: its worktrees' name and
// paths, and its name and folder (task.RenameRecords), its session's name
// (session.RenameIn), its snapshot's pane folders (snapshot.MoveDirsIn)
// and its agents' resume folders (agent.MoveResumeDirsIn), with the
// task_renamed event. Then it says so, as wisp rename always has.
func records() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			newPaths := map[worktree.ID]string{}
			for _, mv := range in.Moves {
				newPaths[mv.Worktree] = mv.To
			}
			if err := task.RenameRecords(ctx, call.Tx, in.TaskID, in.NewName, in.NewSession, in.NewFolder, newPaths); err != nil {
				return nil, err
			}
			if err := session.RenameIn(ctx, call.Tx, check.Rename, key, in.NewSession); err != nil {
				return nil, err
			}
			moved := func(p string) string { return paths.Moved(p, in.OldFolder, in.NewFolder) }
			if _, err := snapshot.MoveDirsIn(ctx, call.Tx, check.Rename, key, func(dir string, _ bool) string { return moved(dir) }, nil, nil); err != nil {
				return nil, err
			}
			if err := agent.MoveResumeDirsIn(ctx, call.Tx, check.Rename, key, func(cwd string, _ pane.ID) string { return moved(cwd) }); err != nil {
				return nil, err
			}
			if err := log.RecordIn(ctx, call.Tx, log.Event{Kind: log.TaskRenamed, Task: in.NewSession, TaskID: key,
				Detail: map[string]any{"from": in.oldSession(), "to": in.NewSession}}); err != nil {
				return nil, err
			}
			fmt.Fprintf(call.Stdout, "wisp: renamed %s to %s\n", in.oldSession(), in.NewSession)
			return nil, nil
		},
	}
}

// branchArgs are a branch step's: the repo whose worktree's branch it
// renames.
type branchArgs struct {
	Repo string `json:"repo"`
}

// branch renames a worktree's branch to the task's new name, for wisp
// rename --branch (worktree.RenameBranch), and says so; one git won't
// rename is kept, and wisp says why, as it always has. Unchecked and
// best effort (preflight finding 29): a branch renamed already is nothing
// to do, so it is safe to run again.
func branch() activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			var a branchArgs
			if err := json.Unmarshal(call.Args, &a); err != nil {
				return nil, errs.New(errs.Internal, "reading a branch step's arguments: %w", err)
			}
			i := -1
			for j, mv := range in.Moves {
				if mv.Repo == a.Repo {
					i = j
				}
			}
			if i < 0 {
				return nil, errs.New(errs.Internal, "the rename of %s has no repo %q", in.oldSession(), a.Repo)
			}
			mv := in.Moves[i]
			switch err := worktree.RenameBranch(ctx, in.TaskID.Qid(), mv.RepoDir, in.OldName, in.NewName); {
			case check.Refused(err):
				return nil, err
			case err != nil:
				fmt.Fprintf(call.Out, "wisp: kept %s's branch %s: %v\n", mv.Repo, in.OldName, err)
			default:
				fmt.Fprintf(call.Stdout, "wisp: renamed %s's branch to %s\n", mv.Repo, in.NewName)
			}
			return nil, nil
		},
	}
}

// links links Claude's folders for the task's conversations to its new
// folder (steps.LinkConversations). Unchecked and best effort: a link
// already there stays, so it is safe to run again.
func links(s steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			return nil, s.LinkConversations(ctx, in.TaskID, in.OldFolder, in.NewFolder, call.Out)
		},
	}
}

// hooks runs the after-worktree-rename hooks (steps.RunRenameHooks).
// Unchecked, so a run that resumes runs them again, and says so; best
// effort, so a failure is a warning.
func hooks(s steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			return nil, s.RunRenameHooks(ctx, in.TaskID, in.OldName, call.Out)
		},
	}
}

// otherDisk is err, but for a move to another disk (task.OtherDiskError),
// which it gives as the conflict it is, saying what to do: the new folder has to be on the same disk as the task's folder.
func otherDisk(err error) error {
	var od *task.OtherDiskError
	if errors.As(err, &od) {
		return errs.New(errs.Conflict, "%v: the new folder has to be on the same disk as the task's folder", od)
	}
	return err
}
