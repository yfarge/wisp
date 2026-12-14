package remove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
)

// Each activity's Do checks the policy first, as the run's caller: every
// key the run needs (mayRemove), so a remove its caller may not finish
// is refused at teardown, before anything changes. The services each Do
// calls check their own key again. Only stop has an undo, before the
// pivot: it brings back the session, or the repos' windows, it closed.
// Teardown can't be undone; its undo says it ran.

// stepArgs are every step's arguments: the remove's input, and the repo a
// per-repo step (teardown:, trash:, forget:, branch:, logs:, records:) is
// for.
type stepArgs struct {
	In   Input  `json:"in"`
	Repo string `json:"repo,omitempty"` // its worktree's RepoName
}

func argsOf(c activity.Call) (stepArgs, error) {
	var a stepArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return a, errs.New(errs.Internal, "reading a remove step's arguments: %w", err)
	}
	return a, nil
}

// target is the Target a per-repo step is for.
func (a stepArgs) target() (Target, error) {
	for _, t := range a.In.Targets {
		if t.Worktree.RepoName == a.Repo {
			return t, nil
		}
	}
	return Target{}, errs.New(errs.Internal, "the remove of %s has no repo %q", a.In.Task, a.Repo)
}

// argsAndTarget reads a per-repo step's arguments and its Target.
func argsAndTarget(c activity.Call) (stepArgs, Target, error) {
	a, err := argsOf(c)
	if err != nil {
		return a, Target{}, err
	}
	t, err := a.target()
	return a, t, err
}

// outputOf reads the output of the done step named step; ok is false when
// it has none.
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

// mayRemove checks, as ctx's caller, every key the remove's services
// check: worktree/remove on each worktree, as its record says who added
// it; worktree/force-remove when forced or letting unpushed commits
// through, as wisp remove checks it; and task/remove and session/stop
// when the task goes.
func mayRemove(ctx context.Context, in Input) error {
	for _, t := range in.Targets {
		if err := check.Check(ctx, "worktree", "remove", facts(in, t)); err != nil {
			return err
		}
	}
	if in.Force || in.AllowUnpushed {
		if err := check.Check(ctx, "worktree", "force-remove", check.Facts{}); err != nil {
			return err
		}
	}
	if !in.TaskGoes {
		return nil
	}
	if err := check.Check(ctx, "task", "remove", check.Facts{Task: string(in.TaskID)}); err != nil {
		return err
	}
	return check.Check(ctx, "session", "stop", check.Facts{Task: string(in.TaskID)})
}

// facts are what worktree/remove asks of t's worktree: its task, and the
// task whose agent added it ("" for the user, or when not known).
func facts(in Input, t Target) check.Facts {
	return check.Facts{Task: string(in.TaskID), Worktree: string(t.Worktree.ID), AddedByTask: t.Worktree.AddedBy.TaskID}
}

// teardownTarget is t as domain-setup's remove services take it.
func teardownTarget(in Input, t Target) runs.TeardownTarget {
	return runs.TeardownTarget{Worktree: t.Worktree, TaskID: in.TaskID.Qid(), Dir: t.TeardownDir, Commands: t.Teardown, Env: t.Env}
}

// unknown is a probe's Unknown, with what it found: a run that parks on
// it says so.
func unknown(format string, a ...any) (probe.Outcome, error) {
	return probe.Unknown, fmt.Errorf(format, a...)
}

// teardown runs a repo's teardown commands in its worktree
// (runs.Teardown): in wisp's own process group with its stdin when the
// run is in the foreground (scripts.InForeground), else in a group of
// their own. It checks every key the run needs first (mayRemove).
// Unchecked, so it is never tried again. What it did can't be undone: its
// undo says so, and how to set the worktree up again.
func teardown() activity.Def {
	return activity.Def{
		Kind: activity.Unchecked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			if err := mayRemove(ctx, a.In); err != nil {
				return nil, err
			}
			return nil, runs.Teardown(ctx, teardownTarget(a.In, t))
		},
		Undo: func(_ context.Context, c activity.Call) error {
			a, t, err := argsAndTarget(c)
			if err != nil || len(t.Teardown) == 0 {
				return err
			}
			fmt.Fprintf(c.Out, "wisp: teardown ran in %s; wisp setup %s sets it up again\n", t.Address, a.In.Task)
			return nil
		},
	}
}

// stopOutput is what stop closed: the task's session (Stopped), or the
// windows of the repos named in Closed. stop always gives one, so its
// undo can tell "closed nothing" from "no output".
type stopOutput struct {
	Stopped bool     `json:"stopped,omitempty"`
	Closed  []string `json:"closed,omitempty"`
	// Moved are the terminals that showed the session, which stop
	// switched away before it stopped it, and where each went.
	Moved []session.Moved `json:"moved,omitempty"`
}

// stop ends what runs in the worktrees before they move, in the task's
// session: the one tagged with its id. When the task goes, it snapshots
// that session (steps.CaptureSnapshot), switches every terminal showing
// it to its last session, or the next (session.SwitchAway), so stopping
// it detaches none, and stops it (session.Stop): stopSwitched, which
// switches them back when the session won't stop. A terminal with no
// other session to go to stays, and is detached. Else
// it closes each repo's windows in it (session.CloseRepoWindows): a window
// that won't close is said and passed over, as wisp remove always has. A
// session that only has the task's name may not be wisp's: stop leaves it,
// and its windows, and says so. A tmux error is stop's error, and makes
// its probe unknown: it never reads as the session having stopped.
//
// Its undo brings back what it closed: the session (steps.ResumeSession),
// switching the terminals it switched away back to it, each that still
// shows the session it went to (session.SwitchBack; one it can't switch
// is a warning), or each repo's windows
// (steps.OpenRepoWindows). With no output (a probe
// found it done after wisp stopped), it brings them back when the session
// ran when planned. A session, or windows, running already are left.
func stop(s steps) activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayRemove(ctx, in); err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			tagged, err := session.FindTagged(key)
			if err != nil {
				return nil, err
			}
			if tagged == "" {
				sayUntagged(c.Out, in)
				return stopOutput{}, nil
			}
			if in.TaskGoes {
				if err := s.CaptureSnapshot(ctx, in.TaskID); err != nil {
					return nil, err
				}
				moved, err := stopSwitched(ctx, key, tagged, session.Stop)
				if err != nil {
					return nil, err
				}
				return stopOutput{Stopped: true, Moved: moved}, nil
			}
			name, open, err := repoWindows(in)
			if err != nil {
				return nil, err
			}
			var out stopOutput
			for _, t := range in.Targets {
				repo := t.Worktree.RepoName
				if !open[repo] {
					continue
				}
				out.Closed = append(out.Closed, repo)
				err := session.CloseRepoWindows(ctx, key, t.Worktree.ID.Qid(), t.Worktree.AddedBy.TaskID, name, repo)
				if errs.CodeOf(err) == errs.RefusedForAgent || errors.Is(err, check.ErrNoCaller) {
					return nil, err
				}
				sayEach(c.Stdout, err)
			}
			return out, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			tagged, err := session.FindTagged(a.In.TaskID.Qid())
			if err != nil {
				return unknown("couldn't tell whether %s runs: %v", a.In.Session, err)
			}
			if a.In.TaskGoes {
				if tagged == "" {
					return probe.Happened, nil
				}
				return probe.NotHappened, nil
			}
			_, open, err := repoWindows(a.In)
			if err != nil {
				return unknown("couldn't list %s's windows: %v", a.In.Session, err)
			}
			if len(open) > 0 {
				return probe.NotHappened, nil // closing them again is safe
			}
			return probe.Happened, nil
		},
		Undo: func(ctx context.Context, c activity.Call) error {
			a, err := argsOf(c)
			if err != nil {
				return err
			}
			in := a.In
			out, ok, err := outputOf[stopOutput](c, "stop")
			if err != nil {
				return err
			}
			key := in.TaskID.Qid()
			if in.TaskGoes {
				stopped := out.Stopped || !ok && in.Running
				if !stopped || session.Tagged(key) != "" {
					return nil
				}
				if err := s.ResumeSession(ctx, in.TaskID); err != nil {
					return err
				}
				if name := session.Tagged(key); name != "" && len(out.Moved) > 0 {
					if err := session.SwitchBack(ctx, key, out.Moved, name); err != nil {
						fmt.Fprintf(c.Out, "wisp: warning: switching the terminals back to %s: %v\n", name, err)
					}
				}
				return nil
			}
			repos := out.Closed
			if !ok && in.Running {
				for _, t := range in.Targets {
					repos = append(repos, t.Worktree.RepoName)
				}
			}
			if len(repos) == 0 || session.Tagged(key) == "" {
				return nil // the session stopped meanwhile: no windows to open
			}
			_, open, err := repoWindows(in)
			if err != nil {
				return err
			}
			for _, repo := range repos {
				if open[repo] {
					continue
				}
				if err := s.OpenRepoWindows(ctx, in.TaskID, repo); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// repoWindows is the task's session, the one tagged with its id ("" for
// none), and which of the targets' repos have windows in it. A tmux
// error is its error, never "none".
func repoWindows(in Input) (name string, open map[string]bool, err error) {
	running, err := session.Running()
	if err != nil {
		return "", nil, err
	}
	if name, err = session.FindTagged(in.TaskID.Qid()); err != nil {
		return "", nil, err
	}
	open = map[string]bool{}
	for _, w := range running[name] {
		for _, t := range in.Targets {
			if session.IsRepoWindow(w.Name, t.Worktree.RepoName) {
				open[t.Worktree.RepoName] = true
			}
		}
	}
	return name, open, nil
}

// sayUntagged says stop left a session named in.Session that runs but
// isn't tagged with the task's id: one made before sessions were tagged,
// or someone else's.
func sayUntagged(stderr io.Writer, in Input) {
	running, err := session.Running()
	if _, ok := running[in.Session]; err != nil || !ok {
		return
	}
	fmt.Fprintf(stderr, "wisp: left the session %s as it is: it isn't tagged with %s's id\n", in.Session, in.Task)
}

// sayEach prints each of err's errors on its own line of stdout, as wisp
// remove says a window that won't close.
func sayEach(stdout io.Writer, err error) {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			fmt.Fprintf(stdout, "wisp: %v\n", e)
		}
	} else if err != nil {
		fmt.Fprintf(stdout, "wisp: %v\n", err)
	}
}

// trashOutput is the trash entry trash made, "" when it removed the
// worktree where it was.
type trashOutput struct {
	Entry string `json:"entry"`
}

// trashIt moves a worktree into the trash (trash.Worktree), checking its
// unsaved work again unless forced: work done since wisp remove checked,
// teardown's included, is a conflict. At the pivot, the first trash, it
// checks first, forced or not, that the session or windows stop stopped
// haven't come back (refuseRunningAgain), then every target's worktree
// before moving any, so new work in any of them undoes the run; a later
// trash checks its own again, and work that appears after the pivot parks
// the run. Where the trash refuses it, the worktree is removed where it
// is. It says the purge deletes its files. Its probe: the path is gone.
func trashIt() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayRemove(ctx, in); err != nil {
				return nil, err
			}
			if t.Worktree.ID == in.Targets[0].Worktree.ID {
				if err := refuseRunningAgain(in); err != nil {
					return nil, err
				}
			}
			if !in.Force && t.Worktree.ID == in.Targets[0].Worktree.ID {
				for _, o := range in.Targets {
					if err := worktree.RefuseUnsaved(ctx, o.Worktree.Path, o.Address, in.AllowUnpushed); err != nil {
						return nil, err
					}
				}
			}
			entry, err := trash.Worktree(ctx, in.TaskID.Qid(), t.Worktree, t.Address, in.TrashDir, in.Force, in.AllowUnpushed, time.Now())
			if err != nil {
				return nil, err
			}
			if entry != "" {
				fmt.Fprintf(c.Stdout, "wisp: deleting its files in the background (log: %s)\n", in.PurgeLog)
			}
			return trashOutput{Entry: entry}, nil
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			_, t, err := argsAndTarget(c)
			if err != nil {
				return probe.Unknown, err
			}
			return gone(t.Worktree.Path)
		},
	}
}

// refuseRunningAgain is the pivot's check that what stop stopped is still
// stopped, forced or not: a conflict when the task goes and its session,
// the one tagged with its id, runs; or when it stays and a target's
// windows are open in it. A run parked after stop, or cut short, may go
// on after you brought them back by hand (wisp resume doesn't take the
// task's lock): trashing the worktrees then would pull them from under
// the agents, and what they write after would be purged. The conflict
// undoes the run, and stop's undo leaves a session, or windows, running.
func refuseRunningAgain(in Input) error {
	if in.TaskGoes {
		tagged, err := session.FindTagged(in.TaskID.Qid())
		if err != nil {
			return err
		}
		if tagged != "" {
			return errs.New(errs.Conflict, "%s's session runs again; run wisp remove %s again", in.Task, in.Task)
		}
		return nil
	}
	_, open, err := repoWindows(in)
	if err != nil {
		return err
	}
	for _, t := range in.Targets {
		if open[t.Worktree.RepoName] {
			return errs.New(errs.Conflict, "%s's windows are open again; run wisp remove %s again", t.Address, t.Address)
		}
	}
	return nil
}

// gone is worktree.Gone, with what it couldn't judge.
func gone(path string) (probe.Outcome, error) {
	if outcome := worktree.Gone(path); outcome != probe.Unknown {
		return outcome, nil
	}
	return unknown("couldn't tell whether %s is gone", path)
}

// forget makes git forget the worktree (worktree.Forget), so its branch
// is free and a worktree of its name can be made again. Its probe: git no
// longer records it (worktree.Forgotten).
func forget() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			if err := mayRemove(ctx, a.In); err != nil {
				return nil, err
			}
			return nil, worktree.Forget(ctx, a.In.TaskID.Qid(), t.Worktree, t.RepoDir)
		},
		Probe: func(ctx context.Context, c activity.Call) (probe.Outcome, error) {
			_, t, err := argsAndTarget(c)
			if err != nil {
				return probe.Unknown, err
			}
			return worktree.Forgotten(ctx, t.RepoDir, t.Worktree.Path), nil
		},
	}
}

// branch deletes the worktree's branch for --delete-branch, only when
// it's merged (worktree.DeleteBranch); a branch kept says why, as does a
// branch wisp can't find. Best effort: its failure is a warning. Its
// probe: the branch is gone.
func branch() activity.Def {
	return activity.Def{
		Kind:       activity.Checked,
		BestEffort: true,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			if err := mayRemove(ctx, a.In); err != nil {
				return nil, err
			}
			switch {
			case t.Branch != "" && t.RepoDir != "":
				err := worktree.DeleteBranch(ctx, a.In.TaskID.Qid(), t.Worktree, t.RepoDir, t.Branch, a.In.BaseRef)
				var refusal *check.Refusal
				if errors.As(err, &refusal) || errors.Is(err, check.ErrNoCaller) {
					return nil, err
				}
				if err != nil {
					fmt.Fprintf(c.Out, "wisp: kept branch %s: %v\n", t.Branch, err)
				} else {
					fmt.Fprintf(c.Stdout, "wisp: deleted branch %s\n", t.Branch)
				}
			case t.Worktree.Missing && t.RepoDir == "":
				fmt.Fprintf(c.Out, "wisp: kept branch: the worktree is gone, and wisp couldn't find the %s repo to delete it from; in that repo, git worktree prune frees it for git branch -d\n", t.Worktree.RepoName)
			case t.Worktree.Missing:
				fmt.Fprintf(c.Out, "wisp: kept branch: the worktree is gone, and git no longer records which branch it had\n")
			}
			return nil, nil
		},
		Probe: func(ctx context.Context, c activity.Call) (probe.Outcome, error) {
			_, t, err := argsAndTarget(c)
			if err != nil {
				return probe.Unknown, err
			}
			if t.Branch == "" || t.RepoDir == "" || !git.LocalBranchExists(ctx, t.RepoDir, t.Branch) {
				return probe.Happened, nil
			}
			return probe.NotHappened, nil
		},
	}
}

// logs deletes the worktree's setup logs and lock file, as Target.Logs
// names them (runs.RemoveLogFiles). Best effort: its failure is a
// warning. Its probe: none of them is there.
func logs() activity.Def {
	return activity.Def{
		Kind:       activity.Checked,
		BestEffort: true,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			if err := mayRemove(ctx, a.In); err != nil {
				return nil, err
			}
			return nil, runs.RemoveLogFiles(ctx, teardownTarget(a.In, t), t.Logs)
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			_, t, err := argsAndTarget(c)
			if err != nil {
				return probe.Unknown, err
			}
			for _, f := range t.Logs {
				if outcome, err := gone(f); err != nil || outcome != probe.Happened {
					return outcome, err
				}
			}
			return probe.Happened, nil
		},
	}
}

// records deletes the worktree's records in the run's transaction, each
// through its owner's service, as wisp remove always has: its setup runs
// (runs.DeleteRunsFor), its member row and its row (task.DeleteRecords),
// and when it was the task's last, the task, its session and snapshot
// (session.DeleteRecord) and its port block (ports.FreeIn). It records
// worktree_removed, and task_removed for the last, in the same
// transaction, and says the worktree was removed.
func records() activity.Def {
	return activity.Def{
		Kind: activity.Local,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, t, err := argsAndTarget(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayRemove(ctx, in); err != nil {
				return nil, err
			}
			key := in.TaskID.Qid()
			if err := runs.DeleteRunsFor(ctx, c.Tx, teardownTarget(in, t)); err != nil {
				return nil, err
			}
			left, err := members.WorktreesOf(c.Tx, in.TaskID)
			if err != nil {
				return nil, err
			}
			taskGone := !slices.ContainsFunc(left, func(id worktree.ID) bool { return id != t.Worktree.ID })
			if err := task.DeleteRecords(ctx, c.Tx, in.TaskID, []worktree.ID{t.Worktree.ID}, taskGone); err != nil {
				return nil, err
			}
			if taskGone {
				if err := session.DeleteRecord(ctx, c.Tx, key); err != nil {
					return nil, err
				}
				if err := ports.FreeIn(ctx, c.Tx, key); err != nil {
					return nil, err
				}
			}
			if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.WorktreeRemoved, Task: in.Task, TaskID: key,
				Repo: t.Worktree.RepoName}); err != nil {
				return nil, err
			}
			if taskGone {
				if err := log.RecordIn(ctx, c.Tx, log.Event{Kind: log.TaskRemoved, Task: in.Task, TaskID: key}); err != nil {
					return nil, err
				}
			}
			fmt.Fprintf(c.Stdout, "wisp: removed %s\n", t.Address)
			return nil, nil
		},
	}
}

// listeners stops the task's own servers listening in its port block, as
// its last worktree goes (ports.StopListeners): those running in its
// folder, in a removed worktree's path, or in the trash entry that
// worktree moved to (listenerFolders), where a server started in it runs
// by now. Best effort, and not undone: it comes after the pivot.
func listeners() activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayRemove(ctx, in); err != nil {
				return nil, err
			}
			folders, err := listenerFolders(c, in)
			if err != nil {
				return nil, err
			}
			return nil, ports.StopListeners(ctx, in.TaskID.Qid(), in.Number, in.Task, folders)
		},
	}
}

// listenerFolders are the folders the task's own servers run in: its
// folder, and each worktree's path and trash entry. The entry is the one
// trash:<repo> gave; a trash step a probe found done gave none, so its
// entries are those trash.EntriesOf finds for the worktree.
func listenerFolders(c activity.Call, in Input) ([]string, error) {
	folders := []string{in.Folder}
	for _, t := range in.Targets {
		folders = append(folders, t.Worktree.Path)
		out, ok, err := outputOf[trashOutput](c, "trash:"+t.Worktree.RepoName)
		if err != nil {
			return nil, err
		}
		if ok {
			if out.Entry != "" {
				folders = append(folders, out.Entry)
			}
			continue
		}
		folders = append(folders, trash.EntriesOf(in.TrashDir, t.Worktree)...)
	}
	return folders, nil
}

// folder deletes the task's folder as its last worktree goes
// (task.RemoveFolder): what's left once its worktrees are in the trash.
// A worktree in it that isn't the task's stays, and so does a folder
// outside the one that holds the trash. Its probe: the folder is gone.
func folder() activity.Def {
	return activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			in := a.In
			if err := mayRemove(ctx, in); err != nil {
				return nil, err
			}
			return nil, task.RemoveFolder(ctx, in.TaskID, in.Folder, filepath.Dir(in.TrashDir), in.Others)
		},
		Probe: func(_ context.Context, c activity.Call) (probe.Outcome, error) {
			a, err := argsOf(c)
			if err != nil {
				return probe.Unknown, err
			}
			return gone(a.In.Folder)
		},
	}
}

// purge starts emptying the trash in the background (steps.Purge), when
// it holds anything (trash.StartPurge). Best effort: the next remove
// starts it again.
func purge(s steps) activity.Def {
	return activity.Def{
		Kind:       activity.Unchecked,
		BestEffort: true,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			a, err := argsOf(c)
			if err != nil {
				return nil, err
			}
			if err := mayRemove(ctx, a.In); err != nil {
				return nil, err
			}
			return nil, trash.StartPurge([]string{a.In.TrashDir}, func() error { return s.Purge(ctx) })
		},
	}
}

// stopSwitched switches every terminal showing the session tagged, the
// task key's, away (session.SwitchAway), then stops the session with
// stopIt (session.Stop), and gives the terminals it moved. A terminal
// with no other session to go to stays, and is detached. A refusal is
// its error before any terminal moves. When the session won't stop, it
// switches the terminals back (session.SwitchBack) before it fails, as
// the step, with no output, can't tell its undo which they were.
func stopSwitched(ctx context.Context, key qid.Qid, tagged string, stopIt func(context.Context, qid.Qid) error) ([]session.Moved, error) {
	var moved []session.Moved
	for _, cl := range session.ClientsOn(tagged) {
		m, err := session.SwitchAway(ctx, key, cl)
		if errs.CodeOf(err) == errs.RefusedForAgent || errors.Is(err, check.ErrNoCaller) {
			return nil, err
		}
		if err == nil {
			moved = append(moved, m)
		}
	}
	if err := stopIt(ctx, key); err != nil {
		if back := session.SwitchBack(ctx, key, moved, tagged); back != nil {
			err = fmt.Errorf("%w; switching the terminals back to %s: %v", err, tagged, back)
		}
		return nil, err
	}
	return moved, nil
}
