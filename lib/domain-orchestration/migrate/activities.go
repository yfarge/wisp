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
// switching Clients away from it. stop always gives one, so the steps
// after it can tell "stopped nothing" from "no output".
type stopOutput struct {
	Stopped bool     `json:"stopped"`
	Clients []string `json:"clients,omitempty"`
}

// stopped reports whether stop stopped the task's session, and the
// terminals to switch back to it: those wisp migrate switched away
// (Input.Clients), and those stop did. A stop a probe found done has no
// output: it was cut short, and is taken to have stopped the session
// only when the session ran when the run started (Input.SessionRan), so
// a run never starts a session that wasn't running.
func stopped(c activity.Call, in Input) (bool, []string, error) {
	out, ok, err := outputOf[stopOutput](c, "stop")
	if err != nil {
		return false, nil, err
	}
	return out.Stopped || !ok && in.SessionRan, append(slices.Clone(in.Clients), out.Clients...), nil
}

// policyErr reports whether err is the policy's: a refusal, or no
// caller. A Steps switch fails only so (Steps.SwitchAway); any other
// error, such as a terminal closed since, is a warning.
func policyErr(err error) bool {
	var refusal *check.Refusal
	return errors.As(err, &refusal) || errors.Is(err, check.ErrNoCaller)
}

// warnOr returns err when it is the policy's, and otherwise prints it on
// out, as wisp migrate does today, and returns nil.
func warnOr(out io.Writer, err error, format string, a ...any) error {
	if err == nil || policyErr(err) {
		return err
	}
	fmt.Fprintf(out, "wisp: "+format+": %v\n", append(a, err)...)
	return nil
}

// switchBack switches each of clients to session (Steps.SwitchBack), one
// at a time, so one that can't switch, a warning, leaves the others.
func switchBack(ctx context.Context, s Steps, out io.Writer, clients []string, session string) error {
	for _, client := range clients {
		if err := warnOr(out, s.SwitchBack(ctx, []string{client}, session), "couldn't switch %s to %s", client, session); err != nil {
			return err
		}
	}
	return nil
}

// comeBack starts the task's session again when stopped says stop
// stopped it and it isn't running (Steps.ResumeSession), and switches
// clients to it once it runs (switchBack).
func comeBack(ctx context.Context, s Steps, out io.Writer, in Input, wasStopped bool, clients []string) error {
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
	return switchBack(ctx, s, out, clients, name)
}

// stop ends the task's running session before its folder moves: it
// snapshots it (Steps.CaptureSnapshot), switches the terminals on it
// away (Steps.SwitchAway; one that can't switch is a warning) and stops
// it (session.Stop). A task whose session isn't running is left; one
// whose name an untagged session has is a conflict (sessionOf). Its
// probe: the session isn't running; but a caller the policy refuses, or
// an untagged session of the task's name, means it stopped nothing. Its
// undo starts the session again where it was, and switches the terminals
// back (comeBack).
func stop(c Config, s Steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			_, ws, err := placeOf(c, c.Store.DB, in)
			if err != nil {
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
			out := stopOutput{Stopped: true}
			// failed switches back the terminals switched away so far.
			failed := func(err error) (any, error) {
				return nil, errors.Join(err, switchBack(ctx, s, call.Out, out.Clients, name))
			}
			for _, client := range s.ClientsOn(name) {
				// One that can't switch away is a warning; it was on the
				// session, so it goes back to it.
				if err := warnOr(call.Out, s.SwitchAway(ctx, client), "couldn't switch %s away from %s", client, name); err != nil {
					return failed(err)
				}
				out.Clients = append(out.Clients, client)
			}
			if err := session.Stop(ctx, key); err != nil {
				return failed(err)
			}
			return out, nil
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
			_, ws, err := placeOf(c, c.Store.DB, in)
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
			wasStopped, clients, err := stopped(call, in)
			if err != nil {
				return err
			}
			return comeBack(ctx, s, call.Out, in, wasStopped, clients)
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
// (movedHere) → Happened; the old one there and the new one not →
// NotHappened; anything else, such as both there, is Unknown. Its undo
// moves the folder back, tells git (worktree.Repair), and removes the
// task folder a lone worktree's move made, once empty. A folder back
// already is told to git still, as git may have it at the new place.
func move(c Config) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(c, c.Store.DB, in)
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
				return nil, otherDisk(err)
			}
			if moved && p.Lone && paths.Inside(filepath.Dir(p.From), c.OldRoot) {
				_ = os.Remove(filepath.Dir(p.From)) // only when empty
			}
			return moveOutput{Moved: moved}, nil
		},
		Probe: func(_ context.Context, call activity.Call) (probe.Outcome, error) {
			in, err := inputOf(call)
			if err != nil {
				return probe.Unknown, err
			}
			p, ws, err := placeOf(c, c.Store.DB, in)
			if err != nil {
				return probe.Unknown, err
			}
			from, ferr := lexists(p.From)
			to, terr := lexists(p.To)
			if ferr != nil || terr != nil {
				return unknown("couldn't tell whether %s or %s is there: %v", p.From, p.To, errors.Join(ferr, terr))
			}
			here := false
			if !from && to {
				if here, err = movedHere(p, ws); err != nil {
					return unknown("couldn't tell whether %s is the task's folder moved from %s: %v", p.To, p.From, err)
				}
			}
			switch {
			case here:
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
			p, ws, err := placeOf(c, c.Store.DB, in)
			if err != nil {
				return err
			}
			from, err := lexists(p.From)
			if err != nil {
				return err
			}
			to, err := lexists(p.To)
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
func repair(c Config) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(c, c.Store.DB, in)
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
			p, ws, err := placeOf(c, c.Store.DB, in)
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
// place (Steps.LinkConversations), before the records forget the old
// one. Unchecked and best effort: a link already there stays, so it is
// safe to run again, and a failure is a warning.
func links(c Config, s Steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, _, err := placeOf(c, c.Store.DB, in)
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
func records(c Config) activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			p, ws, err := placeOf(c, call.Tx, in)
			if err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			m := task.Move{Name: in.Name, From: p.From, To: p.To, Folder: p.Folder, AgentWindow: c.AgentWindow}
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
func folderOf(c Config, in Input) (string, error) {
	t, err := task.GetTask(c.Store, in.TaskID)
	if err != nil {
		return "", err
	}
	return t.Folder, nil
}

// settings writes the task's settings in its new folder
// (Steps.Settings). Its probe: the settings file is there.
func settings(c Config, s Steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			folder, err := folderOf(c, in)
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
			folder, err := folderOf(c, in)
			if err != nil {
				return probe.Unknown, err
			}
			file := filepath.Join(folder, ".claude", "settings.json")
			switch there, err := lexists(file); {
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
// stopped it (Steps.ResumeSession), and switches the terminals back to
// it (comeBack). Its probe: the session runs.
func rebuild(s Steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, call activity.Call) (any, error) {
			in, err := begin(ctx, call)
			if err != nil {
				return nil, err
			}
			wasStopped, clients, err := stopped(call, in)
			if err != nil {
				return nil, err
			}
			return nil, comeBack(ctx, s, call.Out, in, wasStopped, clients)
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
