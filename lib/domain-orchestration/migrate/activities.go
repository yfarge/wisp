package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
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

// Each activity's Do and Undo checks task/migrate first, as the run's
// caller (begin): it refuses every agent, so an agent's migrate is
// refused at stop, before anything changes. The services each calls
// check task/migrate again (check.Migrate). Before the pivot, stop's undo
// starts the session again and move's puts the folder back; repair has
// none of its own, as move's undo tells git.

// begin reads the run's input and checks task/migrate on its task, as
// ctx's caller.
func begin(ctx context.Context, c activity.Call) (Input, error) {
	in, err := inputOf(c)
	if err != nil {
		return in, err
	}
	return in, check.CheckWhy(ctx, check.Migrate, string(in.TaskID))
}

// inputOf reads the run's input, for a probe, which changes nothing and
// so checks nothing.
func inputOf(c activity.Call) (Input, error) {
	var in Input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading a migrate's input: %w", err)
	}
	return in, nil
}

// outputOf reads the output of the done step named step; ok is false when
// it has none: a probe found it done.
func outputOf[T any](c activity.Call, step string) (v T, ok bool, err error) {
	raw := c.Outputs[step]
	if len(raw) == 0 || string(raw) == "null" {
		return v, false, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, false, errs.New(errs.Internal, "reading %s's output: %w", step, err)
	}
	return v, true, nil
}

// unknown is a probe's Unknown, with what it found: a run that parks on
// it says so.
func unknown(format string, a ...any) (probe.Outcome, error) {
	return probe.Unknown, fmt.Errorf(format, a...)
}

// sessionOf is the task's running session, the one tagged with its id
// ("" for none). A session called name, the task's name now, that isn't
// tagged with its id may not be wisp's: the run won't stop it, nor move
// the folder from under it, so it is a conflict. A tmux error is its
// error, never "none".
func sessionOf(key qid.Qid, name string) (string, error) {
	tagged, err := session.FindTagged(key)
	if err != nil || tagged != "" {
		return tagged, err
	}
	all, err := session.Running()
	if err != nil {
		return "", err
	}
	if _, ok := all[name]; ok {
		return "", errs.New(errs.Conflict, "a session called %s runs, and isn't tagged with the task's id, so wisp won't stop it, nor move its folder from under it; stop it, then run wisp migrate again", name)
	}
	return "", nil
}

// stopOutput is what stop did: stopped the task's session, after
// switching the terminals showing it away (Moved, each with the session it
// went to). Clients are the terminals an older build's stop switched
// away, read still for its runs. stop always gives one, so the steps
// after it can tell "stopped nothing" from "no output".
type stopOutput struct {
	Stopped bool            `json:"stopped"`
	Clients []string        `json:"clients,omitempty"`
	Moved   []session.Moved `json:"moved,omitempty"`
}

// stopped reports whether stop stopped the task's session, and the
// terminals to switch back to it: those an older wisp migrate or stop
// switched away (Input.Clients, stopOutput.Clients), and those stop
// moved. A stop a probe found done has no output: it was cut short, and
// is taken to have stopped the session only when the session ran when
// the run started (Input.SessionRan), so a run never starts a session
// that wasn't running.
func stopped(c activity.Call, in Input) (bool, []string, []session.Moved, error) {
	out, ok, err := outputOf[stopOutput](c, "stop")
	if err != nil {
		return false, nil, nil, err
	}
	return out.Stopped || !ok && in.SessionRan, append(slices.Clone(in.Clients), out.Clients...), out.Moved, nil
}

// comeBack starts the task's session again when stopped says stop
// stopped it and it isn't running (steps.ResumeSession), and switches the
// terminals back to it once it runs: those stop moved, each still where
// it went (session.SwitchBack), and an older build's clients
// (switchClients). A terminal it can't switch is a warning.
func comeBack(ctx context.Context, s steps, out io.Writer, in Input, wasStopped bool, clients []string, moved []session.Moved) error {
	key := in.TaskID.Qid()
	name, err := session.FindTagged(key)
	if err != nil {
		return err
	}
	if name == "" && wasStopped {
		if err := s.ResumeSession(ctx, in.TaskID); err != nil {
			return err
		}
		if name, err = session.FindTagged(key); err != nil {
			return err
		}
	}
	if name == "" {
		return nil
	}
	if len(moved) > 0 {
		if err := session.SwitchBack(ctx, key, moved, name); check.Refused(err) {
			return err
		} else if err != nil {
			fmt.Fprintf(out, "wisp: warning: switching the terminals back to %s: %v\n", name, err)
		}
	}
	return switchClients(ctx, in.TaskID, clients, name)
}

// stop ends the task's running session before its folder moves. First it
// checks again that the session is ready to stop (readySession: no agent
// in it mid-turn or waiting on you; a session of its name with no tag is
// tagged), so a run resumed meets the check wisp migrate makes. Then it
// snapshots it (steps.CaptureSnapshot), switches every terminal showing it
// to its last session, or the next, and stops it
// (session.SwitchAwayAndStop, which switches them back when it won't
// stop). A task whose session isn't running is left; one whose name an
// untagged session has is a conflict (sessionOf). Its probe: the session
// isn't running; but a caller the policy refuses, or an untagged session
// of the task's name, means it stopped nothing. Its undo starts the
// session again where it was, and switches the terminals back (comeBack).
func stop(d Deps, s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			_, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return nil, err
			}
			if _, err := readySession(d.Store, ws[0]); err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			name, err := sessionOf(key, ws[0].TaskName)
			if err != nil || name == "" {
				return stopOutput{}, err
			}
			if err := s.CaptureSnapshot(ctx, in.TaskID); err != nil {
				return nil, err
			}
			moved, err := session.SwitchAwayAndStop(ctx, key, name)
			if err != nil {
				return nil, err
			}
			return stopOutput{Stopped: true, Moved: moved}, nil
		},
		Probe: func(ctx context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := begin(ctx, call)
			var refusal *check.Refusal
			if errors.As(err, &refusal) {
				return probe.NotHappened, nil // a caller the policy refuses stopped nothing
			}
			if err != nil {
				return probe.Unknown, err
			}
			_, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return probe.Unknown, err
			}
			name, err := sessionOf(in.TaskID.Qid(), ws[0].TaskName)
			switch {
			case errs.CodeOf(err) == errs.Conflict:
				return probe.NotHappened, nil // a session it won't stop: it stopped nothing
			case err != nil:
				return unknown("couldn't tell whether the session of %s runs: %v", ws[0].TaskName, err)
			case name != "":
				return probe.NotHappened, nil
			}
			return probe.Happened, nil
		},
		Undo: func(ctx context.Context, call activity.Call) error {
			in, err := begin(ctx, call)
			if err != nil {
				return err
			}
			wasStopped, clients, moved, err := stopped(call, in)
			if err != nil {
				return err
			}
			return comeBack(ctx, s, call.Out, in, wasStopped, clients, moved)
		},
	}
}

// moveOutput is whether move moved the folder: false when it wasn't
// there to move.
type moveOutput struct {
	Moved bool `json:"moved"`
}

// move renames the task's folder to its place in the tasks folder
// (task.MoveFolder), never over what is there; a lone worktree's repo
// folder in the old root goes once empty. It is a conflict when the
// task's session runs again: stopped by stop, then started by hand.
//
// Its probe: the folder found at the new place is the task's own
// (worktree.MovedHere) → Happened; the old one there and the new one not →
// NotHappened; anything else, such as both there, is Unknown. Its undo
// moves the folder back, tells git (worktree.Repair), and removes the
// task folder a lone worktree's move made, once empty. A folder back
// already is told to git still, as git may have it at the new place.
func move(d Deps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return nil, err
			}
			name, err := sessionOf(in.TaskID.Qid(), ws[0].TaskName)
			if err != nil {
				return nil, err
			}
			if name != "" {
				return nil, errs.New(errs.Conflict, "the session %s runs again; run wisp migrate again", name)
			}
			moved, err := task.MoveFolder(ctx, check.Migrate, in.TaskID, p.From, p.To)
			if err != nil {
				if p.Folder != p.To {
					_ = os.Remove(p.Folder) // made for the move; only when empty
				}
				return nil, otherDisk(err)
			}
			if moved && p.Lone && paths.Inside(filepath.Dir(p.From), d.Config.Worktree.OldRoot) {
				_ = os.Remove(filepath.Dir(p.From)) // only when empty
			}
			return moveOutput{Moved: moved}, nil
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			p, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return probe.Unknown, err
			}
			from, ferr := worktree.Lexists(p.From)
			to, terr := worktree.Lexists(p.To)
			if ferr != nil || terr != nil {
				return unknown("couldn't tell whether %s or %s is there: %v", p.From, p.To, errors.Join(ferr, terr))
			}
			here := probe.NotHappened
			if !from && to {
				if here, err = worktree.MovedHere(p.moves(ws)); err != nil {
					return unknown("couldn't tell whether %s is the task's folder moved from %s: %v", p.To, p.From, err)
				}
			}
			switch {
			case here == probe.Happened:
				return probe.Happened, nil
			case from && !to:
				return probe.NotHappened, nil
			case from && to:
				return unknown("both %s and %s are there, and wisp can't tell which is the task's", p.From, p.To)
			case to:
				return unknown("%s is there, and isn't the task's folder moved from %s", p.To, p.From)
			}
			return unknown("neither %s nor %s is there", p.From, p.To)
		},
		Undo: func(ctx context.Context, call activity.Call) error {
			in, err := begin(ctx, call)
			if err != nil {
				return err
			}
			out, ok, err := outputOf[moveOutput](call, "move")
			if err != nil || ok && !out.Moved {
				return err
			}
			p, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return err
			}
			from, err := worktree.Lexists(p.From)
			if err != nil {
				return err
			}
			to, err := worktree.Lexists(p.To)
			switch {
			case err != nil:
				return err
			case from && !to:
				// Moved back already, by hand or by an undo cut short
				// before it told git: git is told below.
			case from:
				return errs.New(errs.Conflict, "%s is there again; wisp won't move %s back over it", p.From, p.To)
			case !to:
				return errs.New(errs.Conflict, "%s is gone; wisp can't move it back to %s", p.To, p.From)
			default:
				if _, err := task.MoveFolder(ctx, check.Migrate, in.TaskID, p.To, p.From); err != nil {
					return err
				}
			}
			for _, w := range ws {
				// The folder is back either way: a link git can't mend
				// now is what git worktree repair mends later.
				if err := worktree.Repair(ctx, check.Migrate, in.TaskID.Qid(), p.newPath(w), w.Path); err != nil {
					fmt.Fprintf(call.Out, "wisp: %v; git worktree repair %s, in its repo, tells git where it is\n", err, w.Path)
				}
			}
			if p.Folder != p.To {
				_ = os.Remove(p.Folder) // made for the move; only when empty
			}
			return nil
		},
	}
}

// repair tells git where each of the task's worktrees is now
// (worktree.Repair). Its probe: git has each at its new place
// (worktree.LinkedAt). It has no undo: move's undo tells git again.
func repair(d Deps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return nil, err
			}
			for _, w := range ws {
				if err := worktree.Repair(ctx, check.Migrate, in.TaskID.Qid(), w.Path, p.newPath(w)); err != nil {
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
			p, ws, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return probe.Unknown, err
			}
			for _, w := range ws {
				to := p.newPath(w)
				switch linked, err := worktree.Linked(to); {
				case err != nil:
					return unknown("couldn't tell whether %s is a worktree: %v", to, err)
				case !linked:
					continue // gone, or a folder git doesn't know: Repair leaves it
				}
				switch worktree.LinkedAt(to) {
				case probe.Unknown:
					return unknown("couldn't tell whether git has %s where it is", to)
				case probe.NotHappened:
					return probe.NotHappened, nil
				}
			}
			return probe.Happened, nil
		},
	}
}

// links links Claude's folders for the task's conversations to its new
// place (steps.LinkConversations), before the records forget the old
// one. Unchecked and best effort: a link already there stays, so it is
// safe to run again, and a failure is a warning.
func links(d Deps, s steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, _, err := placeOf(d.Config, d.Store.DB, in)
			if err != nil {
				return nil, err
			}
			return nil, s.LinkConversations(ctx, in.TaskID, p.From, p.To, p.Folder)
		},
	}
}

// records, the pivot, moves the task's records in the run's transaction,
// each through its owner's service: its worktrees' paths, name and folder
// (task.MoveRecords), its session's name (session.RenameIn), its
// snapshot's windows and pane folders (snapshot.MoveDirsIn) and its
// agents' resume folders (agent.MoveResumeDirsIn), with the migrated
// event. An agent's folder moves as its pane's window says: the snapshot
// tells which panes are in agent windows.
func records(d Deps) activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(d.Config, call.Tx, in)
			if err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			m := task.Move{Name: in.Name, From: p.From, To: p.To, Folder: p.Folder, AgentWindow: d.Config.agentWindow}
			if p.Lone {
				m.Repo = p.Repo
			}
			if err := task.MoveRecords(ctx, call.Tx, check.Migrate, in.TaskID, m); err != nil {
				return nil, err
			}
			if err := session.RenameIn(ctx, call.Tx, check.Migrate, key, m.Name); err != nil {
				return nil, err
			}
			agentPane, err := snapshot.MoveDirsIn(ctx, call.Tx, check.Migrate, key, m.Path, m.AgentWindow, m.Window)
			if err != nil {
				return nil, err
			}
			if err := agent.MoveResumeDirsIn(ctx, call.Tx, check.Migrate, key, func(cwd string, paneID pane.ID) string {
				return m.Path(cwd, agentPane[paneID])
			}); err != nil {
				return nil, err
			}
			return nil, log.RecordIn(ctx, call.Tx, log.Event{Kind: log.Migrated, Task: m.Name, TaskID: key,
				Detail: map[string]any{"from": ws[0].SessionName(), "from_folder": p.From, "to_folder": p.To}})
		},
	}
}

// folderOf is the task's folder, as its records say: after the pivot,
// its new one.
func folderOf(d Deps, in Input) (string, error) {
	t, err := task.GetTask(d.Store, in.TaskID)
	if err != nil {
		return "", err
	}
	return t.Folder, nil
}

// settings writes the task's settings in its new folder
// (steps.Settings). Its probe: the settings file is there.
func settings(d Deps, s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			folder, err := folderOf(d, in)
			if err != nil {
				return nil, err
			}
			return nil, s.Settings(ctx, in.TaskID, folder)
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			folder, err := folderOf(d, in)
			if err != nil {
				return probe.Unknown, err
			}
			file := filepath.Join(folder, ".claude", "settings.json")
			switch there, err := worktree.Lexists(file); {
			case err != nil:
				return unknown("couldn't tell whether %s is there: %v", file, err)
			case there:
				return probe.Happened, nil
			}
			return probe.NotHappened, nil
		},
	}
}

// rebuild starts the task's session again at its new place, when stop
// stopped it (steps.ResumeSession), and switches the terminals back to
// it (comeBack). Its probe: the session runs.
func rebuild(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			wasStopped, clients, moved, err := stopped(call, in)
			if err != nil {
				return nil, err
			}
			return nil, comeBack(ctx, s, call.Out, in, wasStopped, clients, moved)
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			name, err := session.FindTagged(in.TaskID.Qid())
			switch {
			case err != nil:
				return unknown("couldn't tell whether the session of %s runs: %v", in.TaskID.DisplayID(), err)
			case name != "":
				return probe.Happened, nil
			}
			return probe.NotHappened, nil
		},
	}
}

// otherDisk is err, but for a move to another disk (task.OtherDiskError),
// which it gives as the conflict it is, saying what to do: put tasks_dir on the old one's disk.
func otherDisk(err error) error {
	var od *task.OtherDiskError
	if errors.As(err, &od) {
		return errs.New(errs.Conflict, "%v: put tasks_dir on the old one's disk", od)
	}
	return err
}
