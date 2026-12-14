package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"wisp/apps/wispd/internal/runner"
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

// meetRun is POST /v1/runs/{id}/meet: wisp resume met the run, cut short,
// holding the task it resumes (F14). wispd resumes it as its stored
// caller, with its stored environment, whoever asks, as a start resumes
// the run that holds its task (runner.Meet), and answers it as a run to
// follow (Following), as it does one it executes already. A parked run
// is its ParkedError, and one another process runs is busy. The caller
// must be allowed to resume the run's task (task/resume); the run's own
// rule (workflow/resume) isn't asked, as wispd would finish the run as it
// started anyway.
func (d Deps) meetRun(w http.ResponseWriter, r *http.Request) {
	x, c, err := d.runAction(r, func(x run.Run) error {
		return check.Check(r.Context(), "task", "resume", check.Facts{Task: string(x.TaskID)})
	})
	if err == nil && x.State == run.Parked {
		err = &run.ParkedError{Run: x, Held: true}
	}
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	err = d.Runner.Meet(r.Context(), x, c)
	if d.Runner.Runs(x.ID) {
		d.reply(w, wire.Started{ID: string(x.ID.Qid()), DisplayID: x.DisplayID, Following: true}, nil)
		return
	}
	if err == nil {
		err = errs.New(errs.Conflict, "run %s isn't cut short: wisp workflow show %s", x.DisplayID, x.DisplayID)
	}
	d.reply(w, nil, err)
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
