package command

import (
	"context"
	"fmt"
	"os"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/archive"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const archiveUsage = "usage: wisp archive [<task>]"

// RunArchive is `wisp archive [<task>]`: it saves the session's snapshot
// and stops it, keeping the worktrees, the records, the databases and the
// number. The task is hidden from the default list; wisp resume brings it
// back, agents and all.
//
// Its checks run here, before anything changes. Then it plans the archive
// (archive.Plan), starts its run as you or the agent (startRun), which
// locks the task, and runs it here (runForeground). From inside the
// session it stops, it switches the terminal away first, then hands the
// run off to a detached wisp _run (Decision 27): it would die with the
// session partway through. Until the session stops, a failure or a Ctrl-C
// undoes it.
func RunArchive(args []string) error {
	if len(args) > 1 {
		return errs.UsageText(archiveUsage)
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, by, done, err := settledArchive(st, cfg, name)
	if err != nil {
		return err
	}
	if done {
		fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", t.Task.Name, t.Task.Name)
		return nil
	}
	w := t.Members[0]
	running, err := archiveSession(w)
	if err != nil {
		return err
	}
	in := archive.Input{TaskID: w.TaskID, Task: w.TaskName, Session: running}
	if running == "" {
		in.Session = w.SessionName()
	}
	ctx := context.Background()
	b := run.Begin{Workflow: archive.Name, Plan: archive.Plan(), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(),
		Task: in.Task, Input: in}

	if running != "" && tmux.CurrentSession() == running {
		if err := tmux.SwitchToLast(""); err != nil {
			return errs.New(errs.Internal, "couldn't switch away to stop the session: %w", err)
		}
		r, err := startRun(ctx, st, cfg, by, b)
		if err != nil {
			return err
		}
		e, err := newEngine(st, cfg, os.Stderr)
		if err != nil {
			return err
		}
		if err := e.Release(r.ID); err != nil {
			return err
		}
		if err := detach(r); err != nil {
			return err
		}
		fmt.Printf("wisp: archiving %s in the background; wisp resume %s brings it back (log: %s)\n", in.Task, in.Task, runsLog())
		return nil
	}
	r, err := startRun(ctx, st, cfg, by, b)
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	if _, err := runForeground(ctx, e, r.ID); err != nil {
		return err
	}
	fmt.Printf("wisp: archived %s; wisp resume %s brings it back\n", in.Task, in.Task)
	return nil
}

// settledArchive reads the task wisp archive [<name>] archives, and who
// asks, once no unfinished run holds it: a run cut short is finished
// first, and a parked or busy one is the error, as Start would meet it
// (Decisions 12, 14 and 29). The archive is planned from the task as it
// is after. done says the run it finished was an archive of the task
// that completed: nothing is left to do. One it finished undoing
// archived nothing, so the archive goes on.
func settledArchive(st *sqlite.Store, cfg *config.Config, name string) (t target, by actor.Actor, done bool, err error) {
	t, by, err = resolveArchive(st, cfg, name)
	if err != nil {
		return t, by, false, err
	}
	h, err := meetTaskHolder(st, by, t.Task.ID)
	if err != nil || h == nil {
		return t, by, false, err
	}
	if h.Workflow == archive.Name {
		done, err := completed(st, h)
		if err != nil || done {
			return t, by, done, err
		}
	}
	t, by, err = resolveArchive(st, cfg, name)
	return t, by, false, err
}

// resolveArchive reads the task wisp archive [<name>] archives, and who
// asks, and checks the policy lets them. A task is archived whole.
func resolveArchive(st *sqlite.Store, cfg *config.Config, name string) (target, actor.Actor, error) {
	t, err := lookupChange(st, cfg, name)
	if err != nil {
		return target{}, actor.Actor{}, err
	}
	by := currentActor(st)
	if err := refuseAgent(by, "task", "archive", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return target{}, actor.Actor{}, err
	}
	if t.Worktree != nil {
		return target{}, actor.Actor{}, errs.New(errs.Usage, "a task is archived whole; wisp archive %s archives it", t.Task.Name)
	}
	return t, by, nil
}

// archiveSession is the name of the task's running session, "" for none.
// The run's stop stops only the session tagged with the task's id, so one
// of the task's name with no tag, as sessions made before they were
// tagged have, is tagged first (tagIfUntagged), as wisp migrate does:
// wisp archive stops it, as it always has.
func archiveSession(w *task.Worktree) (string, error) {
	name := runningSession(w)
	if name == "" {
		return "", nil
	}
	if err := tagIfUntagged(name, w.TaskID); err != nil {
		return "", err
	}
	return name, nil
}
