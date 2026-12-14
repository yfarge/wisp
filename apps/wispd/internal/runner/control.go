package runner

import (
	"context"

	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/run"
)

// Resume executes again a parked or interrupted run, as its stored
// caller, with its stored environment and the secret-named variables of
// c.Env, the resumer's (run.ResumeEnv), under c's config and -v. It
// returns the run as wispd claimed it, once it has, to watch. A run this
// wispd executes, one another live process runs, one that has ended, and
// one of a workflow wispd doesn't run are conflicts, and stay as they
// are; so is every run while ReleaseAll runs. The caller's policy check
// (workflow/resume) is the request's. A workflow's Ready check runs first,
// as the resumer, with the resumer's environment: its refusal leaves the
// run as it is. A run of a OneAtATime workflow may wait its turn: Resume
// returns it queued (Queued).
func (r *Runner) Resume(ctx context.Context, id run.ID, c Command) (run.Run, error) {
	if err := r.ready(ctx, id, c); err != nil {
		return run.Run{}, err
	}
	x, err := r.claimFor(id, c, func(e *run.Engine, x *execution) func() (run.Run, error) {
		return func() (run.Run, error) { return e.Execute(r.ctx, id, x.sig) }
	})
	if err != nil {
		return run.Run{}, err
	}
	return r.claimed(ctx, x, id)
}

// ready runs the Ready check of the run id's workflow, if it has one, as
// ctx's caller with c.Env as its environment, unless this wispd executes
// the run already, or it can't be read: Resume gives those errors.
func (r *Runner) ready(ctx context.Context, id run.ID, c Command) error {
	if r.executing(id) != nil || r.restarting() {
		return nil
	}
	got, err := run.Get(r.d.Store.DB, id)
	if err != nil {
		return nil
	}
	w, ok := r.d.Workflows(c.Config).Get(got.Workflow, got.Version)
	if !ok || w.Ready == nil {
		return nil
	}
	return w.Ready(stdio.WithEnv(ctx, c.Env), r.d.Store, got)
}

// Cancel cancels a run, and returns it as it was. Of a run this wispd
// executes, it asks it to cancel as RequestCancel does, with its
// conflicts (undoing already, or past its pivot), and sends the execution
// Cancel, whose engine says on the run's stream what it does (cancelling,
// or past the point of no return, finishing). One queued and parked, not
// claimed yet, isn't asked: takeTurn undoes it. Of one another live
// process runs, or one this wispd has released to restart, it asks it to
// cancel (RequestCancel): its owner, or the next wispd, undoes it. A
// run of a workflow wispd doesn't run is a conflict. A parked or
// interrupted run is undone by wispd (CancelParked), as an execution to
// watch, with the canceller's secret-named variables, as Resume runs
// one; Cancel returns once wispd has claimed it, or with the conflict of
// one past its pivot. An ended run is a conflict. The caller's policy
// check (workflow/cancel) is the request's.
func (r *Runner) Cancel(ctx context.Context, id run.ID, c Command) (run.Run, error) {
	got, err := run.Get(r.d.Store.DB, id)
	if err != nil {
		return got, err
	}
	if x := r.executing(id); x != nil {
		// A queued run is marked first, so it is undone however its turn
		// comes (takeTurn); a parked one, not claimed yet, can't be marked.
		var err error
		if !x.queued.Load() || got.State != run.Parked {
			err = r.control(c).RequestCancel(ctx, id)
		}
		x.signal(run.Cancel)
		x.cancelOnce.Do(func() { close(x.cancelled) })
		return got, err
	}
	if err := r.runs(c, got); err != nil {
		return got, err
	}
	// A run another process runs is asked to cancel, and so is one this
	// wispd has released to restart: the next wispd, resuming it, sees
	// the request and undoes it.
	going := got.State == run.Running || got.State == run.Undoing
	if going && (!run.Interrupted(got, r.d.Alive) || r.restarting()) {
		return got, r.control(c).RequestCancel(ctx, id)
	}
	x, err := r.claimFor(id, c, func(e *run.Engine, _ *execution) func() (run.Run, error) {
		return func() (run.Run, error) { return e.CancelParked(r.ctx, id) }
	})
	if err != nil {
		return got, err
	}
	if _, err := r.claimed(ctx, x, id); err != nil {
		return got, err
	}
	return got, nil
}

// Abandon ends a parked or interrupted run past its pivot, or one parked
// in its undo, failed, undoing nothing (run.Engine.Abandon, which checks
// workflow/abandon as ctx's actor), and returns it as it ends. A run this
// wispd executes, and one of a workflow it doesn't run, are conflicts.
func (r *Runner) Abandon(ctx context.Context, id run.ID, c Command) (run.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live[id] != nil {
		return run.Run{}, r.beingRun(id)
	}
	// The run's last end here, a park, is over: a watch reads the abandon.
	delete(r.ended, id)
	was, err := run.Get(r.d.Store.DB, id)
	if err != nil {
		return was, err
	}
	if err := r.runs(c, was); err != nil {
		return run.Run{}, err
	}
	got, err := r.control(c).Abandon(ctx, id)
	r.d.Wake()
	return got, err
}

// claimFor starts an execution of the run id, under r.mu, doing what do
// gives, once the run is one this process could claim now
// (run.Engine.Claimable) of a workflow wispd runs. Its engine has c's
// config and -v, and the run's stored environment with the secret-named
// variables of c.Env (run.ResumeEnv), less WISP_FORBID_STORE.
func (r *Runner) claimFor(id run.ID, c Command, do func(e *run.Engine, x *execution) func() (run.Run, error)) (*execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.releasing {
		return nil, errs.New(errs.Conflict, "wispd is restarting; try again in a moment")
	}
	if r.live[id] != nil {
		return nil, r.beingRun(id)
	}
	got, err := run.Get(r.d.Store.DB, id)
	if err != nil {
		return nil, err
	}
	env := without(run.ResumeEnv(got.Env, c.Env), forbidVar)
	if env == nil {
		env = []string{}
	}
	reg := r.d.Workflows(c.Config)
	x := newExecution()
	e := r.engine(reg, x, env, c.Verbose)
	if err := e.Claimable(got); err != nil {
		return nil, err
	}
	w, ok := reg.Get(got.Workflow, got.Version)
	if !ok {
		return nil, errs.New(errs.Conflict, "wispd doesn't run %s v%d", got.Workflow, got.Version)
	}
	r.begin(e, w, x, id, env, do(e, x))
	return x, nil
}

// runs is nil when wispd runs got's workflow under c's config, else the
// conflict: a run of any other, as a newer build's, is left as it is.
func (r *Runner) runs(c Command, got run.Run) error {
	if _, ok := r.d.Workflows(c.Config).Get(got.Workflow, got.Version); !ok {
		return errs.New(errs.Conflict, "wispd doesn't run %s v%d", got.Workflow, got.Version)
	}
	return nil
}

// claimed waits until x has claimed its run, or waits its turn to, and
// gives the run as claimed, or as it is while it waits; the execution's
// error when it stopped first (another process claimed the run, or a
// check refused it); ctx's when it ends first.
func (r *Runner) claimed(ctx context.Context, x *execution, id run.ID) (run.Run, error) {
	if x.waitClaim(ctx) {
		if x.first.ID == "" {
			return run.Get(r.d.Store.DB, id)
		}
		return x.first, nil
	}
	if err := ctx.Err(); err != nil {
		return run.Run{}, err
	}
	return run.Run{}, x.err
}

// control is an engine for what changes a run without executing it here
// (RequestCancel, Abandon): c's config, no writers.
func (r *Runner) control(c Command) *run.Engine {
	return run.New(r.d.Store, r.d.Workflows(c.Config), run.Options{
		Self: r.d.Self, Alive: r.d.Alive, Scope: r.d.Scope, Now: r.d.Now,
		Committed: func(run.ID) { r.d.Wake() },
	})
}

// beingRun is the conflict of a run this wispd executes, as the engine
// words one another process runs.
func (r *Runner) beingRun(id run.ID) error {
	return errs.New(errs.Conflict, "run %s is being run by pid %d", id.DisplayID(), r.d.Self.PID)
}
