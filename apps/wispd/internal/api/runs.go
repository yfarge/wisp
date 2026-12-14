package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// runRoutes are POST /v1/runs/{id}/resume, cancel, abandon and meet.
func (d Deps) runRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		http.MethodPost + " " + wire.PathRun + "{id}/" + wire.RunResume:  d.resumeRun,
		http.MethodPost + " " + wire.PathRun + "{id}/" + wire.RunCancel:  d.cancelRun,
		http.MethodPost + " " + wire.PathRun + "{id}/" + wire.RunAbandon: d.abandonRun,
		http.MethodPost + " " + wire.PathRun + "{id}/" + wire.RunMeet:    d.meetRun,
	}
}

// meetRun is POST /v1/runs/{id}/meet: the run, cut short, holding a
// task its caller resumes, which wispd finishes first (meet), answered as
// a run to follow (Following), once its execution has claimed it,
// however soon it ends: the answer comes from that claim. wisp resume
// meets its task's holder itself (resumeTask); this is the same meet by
// the run's id.
func (d Deps) meetRun(w http.ResponseWriter, r *http.Request) {
	x, c, err := d.runAction(r, nil)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	got, err := d.meet(r.Context(), x, c)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	queued, lines := d.waiting(got.ID, got.Workflow)
	d.reply(w, wire.Started{ID: string(got.ID.Qid()), DisplayID: got.DisplayID, Lines: lines, Queued: queued, Following: true}, nil)
}

// meet finishes x, a run cut short holding a task ctx's caller resumes
// (F14): the caller must be allowed to resume the run's task
// (task/resume); the run's own rule (workflow/resume) isn't asked, as
// wispd would finish the run as it starts anyway, so this stays stricter
// than wisp workflow resume. A parked run is its ParkedError, held, and
// one another process runs is busy. wispd resumes any other as wisp
// workflow resume does (runner.Resume), as its stored caller. The run's
// secret-named variables come from c's environment only when the caller
// is the run's own (ownRun); another caller's are left out, so the run
// has its stored environment alone. A run of a workflow wispd doesn't
// run is a conflict, and stays as it is.
func (d Deps) meet(ctx context.Context, x run.Run, c runner.Command) (run.Run, error) {
	if err := check.Check(ctx, "task", "resume", check.Facts{Task: string(x.TaskID)}); err != nil {
		return run.Run{}, err
	}
	switch {
	case x.State == run.Parked:
		return run.Run{}, &run.ParkedError{Run: x, Held: true}
	case !run.Interrupted(x, d.Alive):
		return run.Run{}, &run.BusyError{Holder: x}
	}
	if !ownRun(ctx, x) {
		c.Env = run.Storable(c.Env)
	}
	return d.Runner.Resume(ctx, x.ID, c)
}

// ownRun reports whether ctx's caller is x's stored caller, as wisp
// workflow resume would fill x's secrets for it: the user of a run the
// user started, or an agent of a run an agent of its own task started
// (workflow/resume).
func ownRun(ctx context.Context, x run.Run) bool {
	by, _ := actor.From(ctx)
	return by.Kind == x.Caller.Kind && check.Check(ctx, "workflow", "resume", check.Facts{RunTask: run.RunTask(x)}) == nil
}

// resumeRun is POST /v1/runs/{id}/resume: wispd executes the parked or
// interrupted run again (runner.Resume), and answers wire.Started, to
// watch: Queued, saying so, when it waits its turn (waiting). An agent may resume only a run an agent of its own task started
// (workflow/resume).
func (d Deps) resumeRun(w http.ResponseWriter, r *http.Request) {
	x, c, err := d.runAction(r, func(x run.Run) error {
		return check.Check(r.Context(), "workflow", "resume", check.Facts{RunTask: run.RunTask(x)})
	})
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	got, err := d.Runner.Resume(r.Context(), x.ID, c)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	queued, lines := d.waiting(got.ID, got.Workflow)
	d.reply(w, wire.Started{ID: string(got.ID.Qid()), DisplayID: got.DisplayID, Lines: lines, Queued: queued}, nil)
}

// cancelRun is POST /v1/runs/{id}/cancel: wispd cancels the run
// (runner.Cancel), and answers it as it was. An agent may cancel only a
// run an agent of its own task started (workflow/cancel).
func (d Deps) cancelRun(w http.ResponseWriter, r *http.Request) {
	x, c, err := d.runAction(r, func(x run.Run) error {
		return check.Check(r.Context(), "workflow", "cancel", check.Facts{RunTask: run.RunTask(x)})
	})
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	was, err := d.Runner.Cancel(r.Context(), x.ID, c)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.reply(w, runner.RunOf(was, run.Interrupted(was, d.Alive)), nil)
}

// abandonRun is POST /v1/runs/{id}/abandon: wispd ends the run failed,
// undoing nothing (runner.Abandon), and answers it as it ends. It is the
// user's alone (workflow/abandon), whatever the run.
func (d Deps) abandonRun(w http.ResponseWriter, r *http.Request) {
	if err := check.Check(r.Context(), "workflow", "abandon", check.Facts{}); err != nil {
		d.reply(w, nil, err)
		return
	}
	x, c, err := d.runAction(r, nil)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	got, err := d.Runner.Abandon(r.Context(), x.ID, c)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.reply(w, runner.RunOf(got, false), nil)
}

// runAction reads the request's run and its wire.RunCommand, with the
// config loaded for it, once allowed (nil for none) passes the run.
func (d Deps) runAction(r *http.Request, allowed func(run.Run) error) (run.Run, runner.Command, error) {
	if d.Runner == nil || d.LoadConfig == nil {
		return run.Run{}, runner.Command{}, errs.New(errs.Internal, "this wispd runs no workflows")
	}
	x, err := run.Find(d.Store.DB, r.PathValue("id"))
	if err != nil {
		return x, runner.Command{}, err
	}
	if allowed != nil {
		if err := allowed(x); err != nil {
			return x, runner.Command{}, err
		}
	}
	var in wire.RunCommand
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return x, runner.Command{}, errs.New(errs.Usage, "the request's body isn't a run command: %v", err)
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		return x, runner.Command{}, err
	}
	d.logWarnings(warnings)
	return x, runner.Command{Config: cfg, Verbose: in.Verbose, Env: in.Env}, nil
}
