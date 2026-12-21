package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// setupRoutes are wisp setup's, POST /v1/tasks/setup, and a setup run's
// moments, which the process that runs its commands posts: POST
// /v1/setup/{id}/started, finished, retry and closed. wispd is the only
// writer of a setup run; the process only runs its commands.
func (d Deps) setupRoutes() map[string]http.HandlerFunc {
	action := func(a string) string { return http.MethodPost + " " + wire.PathSetup + "{id}/" + a }
	return map[string]http.HandlerFunc{
		http.MethodPost + " " + wire.PathSetupTask: d.setupTask,
		http.MethodGet + " " + wire.PathSetupState: d.setupState,
		action(wire.SetupStartedAction):            d.setupStarted,
		action(wire.SetupFinishedAction):           d.setupFinished,
		action(wire.SetupRetryAction):              d.setupRetry,
		action(wire.SetupClosedAction):             d.setupClosed,
	}
}

// setupTask is POST /v1/tasks/setup, wisp setup [<task>[/<repo>]], when
// task/setup lets the caller (an agent reruns only its own task's and its
// sub tasks'). Each worktree's setup reruns in its setup window when its
// session runs: wispd begins the run and opens the window, which does the
// work. One whose session doesn't run is a step the client runs in your
// terminal, holding the worktree's setup lock, and asks for its run with
// Here (setupHere). A worktree that can't start is said, and the others go
// on.
func (d Deps) setupTask(w http.ResponseWriter, r *http.Request) {
	var in wire.SetupTask
	t, cfg, lines, ok := d.changeOfConfig(w, r, "setup", &in, &in.Ref)
	if !ok {
		return
	}
	if err := check.Check(r.Context(), "task", "setup", check.Facts{Task: string(t.Task.ID)}); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	if in.Here {
		d.setupHere(w, r.Context(), cfg, t, lines)
		return
	}
	steps := make([]wire.SetupStep, 0, len(t.Worktrees()))
	for _, wt := range t.Worktrees() {
		steps = append(steps, d.setupStep(cfg, wt))
	}
	if len(steps) == 0 {
		steps = append(steps, wire.SetupStep{}) // the config's warnings are still said
	}
	steps[0].Lines = append(lines, steps[0].Lines...)
	d.reply(w, wire.SetupSteps{Steps: steps}, nil)
}

// setupState is GET /v1/setup?ref=, wisp setup --wait's read: where the
// setup of the one worktree ref names stands (runs.StateOf), and its
// latest run's log, reading only that worktree, as a window waiting for
// it asks once a second. A task with no worktrees has nothing to wait
// for: not run.
func (d Deps) setupState(w http.ResponseWriter, r *http.Request) {
	t, err := d.resolve(r.Context(), r.URL.Query().Get("ref"), r.Header.Get(wire.HeaderCwd), "")
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	if t.Worktree == nil && len(t.Members) == 0 {
		d.reply(w, wire.SetupState{State: runs.NotRun.String()}, nil)
		return
	}
	wt, err := t.One()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	session, window := wt.SessionName(), runs.WindowName(wt.RepoName, wt.InTask)
	state, run := runs.StateOf(d.Store, wt.ID, func() bool { return tmux.WindowExists(session, window) })
	out := wire.SetupState{State: state.String(), Address: wt.Address()}
	if run != nil {
		out.Log = run.LogPath
	}
	d.reply(w, out, nil)
}

// setupStep reruns wt's setup in its setup window, or gives the step that
// runs it in your terminal when its session doesn't run. A setup window
// still open on a failed run reruns it there (retryInWindow). It holds
// wt's setup lock in wispd (lockSetup), so a second wisp setup at once
// finds the first one's run running.
func (d Deps) setupStep(cfg compose.Config, wt *task.Worktree) wire.SetupStep {
	if len(cfg.Repo.SetupFor(wt.Repo)) == 0 {
		return wire.SetupStep{Lines: []wire.Line{lineOn(fmt.Sprintf("wisp: no setup configured for %s (add setup = [...] to config.toml)", wt.Address()), true)}}
	}
	session, window := wt.SessionName(), runs.WindowName(wt.RepoName, wt.InTask)
	if !tmux.SessionExists(session) {
		return wire.SetupStep{Here: &wire.SetupHere{Address: wt.Address(), Lock: runs.LockFile(d.Store, wt.ID)}}
	}
	defer lockSetup(wt.ID)()
	windowOpen := func() bool { return tmux.WindowExists(session, window) }
	if windowOpen() {
		return d.retryInWindow(wt, session, window)
	}
	if state, _ := runs.StateOf(d.Store, wt.ID, windowOpen); state == runs.Running {
		return failedStep(fmt.Errorf("%w for %s (wisp setup in a terminal)", scripts.ErrRunning, wt.Address()))
	}
	id, err := resume.BeginSetup(d.Store, wt, d.logErr)
	if err != nil {
		return failedStep(err)
	}
	if err := (resume.Deps{Store: d.Store, Exe: d.Exe}).OpenSetupWindow(wt, id); err != nil {
		return failedStep(err)
	}
	return wire.SetupStep{Lines: []wire.Line{lineOn(fmt.Sprintf("wisp: setup started in %s:%s", session, window), true)}}
}

// setupLocks holds a mutex for each worktree whose setup wisp setup has
// started in this wispd, by its id.
var setupLocks sync.Map

// lockSetup locks the setup of worktree id in wispd until the function it
// gives is called.
func lockSetup(id worktree.ID) (unlock func()) {
	m, _ := setupLocks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// retryInWindow reruns wt's failed setup in its setup window, which is
// still open on the failure, as r there does: it types r into the pane
// that runs the window's process (setupPane), whose process posts the
// retry, and waits up to retryBegins for the next run to begin. A setup
// still running in the window, or one that succeeded, is refused.
func (d Deps) retryInWindow(wt *task.Worktree, session, window string) wire.SetupStep {
	state, failed := runs.StateOf(d.Store, wt.ID, func() bool { return true })
	if state == runs.Running {
		return failedStep(fmt.Errorf("setup is running in %s:%s", session, window))
	}
	if state != runs.Failed {
		return failedStep(fmt.Errorf("the setup window is already open in %s:%s; close it (q) to run setup again", session, window))
	}
	pane, err := setupPane(session, window)
	if err == nil && pane.InMode {
		err = tmux.LeaveMode(pane.ID)
	}
	if err == nil {
		err = tmux.TypeText(pane.ID, "r")
	}
	if err != nil {
		return failedStep(err)
	}
	for deadline := time.Now().Add(retryBegins); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		latest, err := runs.Latest(d.Store, wt.ID)
		if err != nil {
			return failedStep(err)
		}
		if latest != nil && latest.ID != failed.ID {
			return wire.SetupStep{Lines: []wire.Line{lineOn(fmt.Sprintf("wisp: setup started again in %s:%s", session, window), true)}}
		}
	}
	return failedStep(fmt.Errorf("the setup window in %s:%s didn't start the next run; press r there if it offers r, or close it and run wisp setup again", session, window))
}

// setupPane is the pane of the setup window that runs its process (wisp
// _setup), whichever pane of the window it is.
func setupPane(session, window string) (tmux.WindowPane, error) {
	panes, err := tmux.WindowPanes(session, window)
	if err != nil {
		return tmux.WindowPane{}, err
	}
	for _, p := range panes {
		if runs.IsWindowCommand(p.StartCommand) {
			return p, nil
		}
	}
	return tmux.WindowPane{}, fmt.Errorf("no pane of %s:%s runs its setup", session, window)
}

// retryBegins is how long wisp setup waits for a setup window it typed r
// in to begin the next run.
const retryBegins = 2 * time.Second

// failedStep is a worktree whose setup couldn't start, saying why.
func failedStep(err error) wire.SetupStep {
	return wire.SetupStep{Failed: true, Lines: []wire.Line{lineOn("wisp: "+err.Error(), false)}}
}

// setupHere begins a run of the one worktree t names, whose setup the
// client runs in your terminal, holding its lock, and answers it. A
// session that started since wispd answered the step is a conflict: its
// setup window is where the setup runs now.
func (d Deps) setupHere(w http.ResponseWriter, ctx context.Context, cfg compose.Config, t task.Target, lines []wire.Line) {
	wt, err := t.One()
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	if session := wt.SessionName(); tmux.SessionExists(session) {
		d.replyAfter(w, lines, errs.New(errs.Conflict, "%s's session %s started meanwhile; wisp setup %s again reruns it in its setup window", wt.Address(), session, wt.Address()))
		return
	}
	if len(cfg.Repo.SetupFor(wt.Repo)) == 0 {
		d.replyAfter(w, lines, errs.New(errs.Usage, "no setup configured for %s", wt.Address()))
		return
	}
	id, err := resume.BeginSetup(d.Store, wt, d.logErr)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	script, err := d.startRun(ctx, cfg, id, wt, "")
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	d.reply(w, wire.SetupRun{ID: string(id), DisplayID: id.DisplayID(), SetupScript: script}, nil)
}

// setupStarted is POST /v1/setup/{id}/started: the setup window starts
// run id, of the worktree the body names, which must be the run's. When
// task/setup lets the caller, wispd records the window's pane and the
// script, sets the window working, and answers the run by its qid, with
// the script, read from the config now. The pane must be a pane of the
// run's own task's session, so a run's status never lands in another
// task's pane; one it can't register is logged: the run goes on, with no
// status.
func (d Deps) setupStarted(w http.ResponseWriter, r *http.Request) {
	var in wire.SetupStarted
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the setup run's start: %v", err))
		return
	}
	cfg, lines, ok := d.requestConfig(w)
	if !ok {
		return
	}
	id, _, wt, err := d.setupRun(r)
	if err == nil {
		err = d.namesRun(r, cfg, in.Ref, id, wt)
	}
	if err == nil {
		err = check.Check(r.Context(), "task", "setup", check.Facts{Task: string(wt.TaskID)})
	}
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	var paneID pane.ID
	if in.Pane != "" {
		ev, _ := caller.FromContext(r.Context())
		var paneTask task.ID
		if paneID, paneTask, err = d.wispPane(ev.TmuxSocket, in.Pane); err != nil {
			d.logf("setup run %s: its window's pane %s has no status: %v", id.DisplayID(), in.Pane, err)
			paneID = ""
		} else if paneTask != wt.TaskID {
			d.replyAfter(w, lines, errs.New(errs.Usage, "pane %s isn't in %s's session, setup run %s's", in.Pane, wt.Name, id.DisplayID()))
			return
		}
	}
	script, err := d.startRun(r.Context(), cfg, id, wt, paneID)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	d.reply(w, wire.SetupRun{ID: string(id), DisplayID: id.DisplayID(), SetupScript: script}, nil)
}

// namesRun checks that ref names run id's worktree, as the setup window
// was opened for it.
func (d Deps) namesRun(r *http.Request, cfg compose.Config, ref string, id runs.ID, wt *task.Worktree) error {
	t, err := d.resolveIn(r.Context(), cfg, ref, r.Header.Get(wire.HeaderCwd), "")
	if err != nil {
		return err
	}
	named, err := t.One()
	if err != nil {
		return err
	}
	if named.ID != wt.ID {
		return errs.New(errs.Usage, "setup run %s isn't %s's", id.DisplayID(), named.Address())
	}
	return nil
}

// startRun records that run id of wt starts, in the setup window whose
// pane is paneID ("" in a terminal): its script, from the config, and the
// window's pane, which turns working. It gives what the run runs.
func (d Deps) startRun(ctx context.Context, cfg compose.Config, id runs.ID, wt *task.Worktree, paneID pane.ID) (wire.SetupScript, error) {
	run, err := runs.Get(d.Store, id)
	if err != nil {
		return wire.SetupScript{}, err
	}
	// A run that ended keeps its script, pane and window as they were: a
	// start posted again, as by a wisp _setup run by hand, would mark the
	// window working with no end to follow.
	if run.Finished() {
		return wire.SetupScript{}, errs.New(errs.Conflict, "setup run %s has ended", id.DisplayID())
	}
	// The run's number is the task's, which Begin gave it.
	number, err := resume.Number(d.Store, wt.TaskID, wt.SessionName())
	if err != nil {
		return wire.SetupScript{}, err
	}
	cmds := cfg.Repo.SetupFor(wt.Repo)
	tx, err := d.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return wire.SetupScript{}, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := runs.Started(tx, id, paneID, cmds); err != nil {
		return wire.SetupScript{}, err
	}
	var ch report.Changed
	if paneID != "" {
		if ch, err = report.SetRunStatus(tx, paneID, status.Change{Status: status.Working, SetupRunID: id.Qid()}, d.Logf); err != nil {
			return wire.SetupScript{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return wire.SetupScript{}, err
	}
	d.redraw(ch)
	d.wake()
	if cmds == nil {
		cmds = []string{}
	}
	return wire.SetupScript{Script: cmds, Env: resume.SetupEnv(cfg.Setup.Exec, wt, number).Map(), Exec: cfg.Setup.Exec, Log: run.LogPath}, nil
}

// setupFinished is POST /v1/setup/{id}/finished: run id ended with the
// body's exit code. When task/setup lets the caller, wispd records the
// end (report.FinishSetup): the lockfiles' hashes, setup_finished, and
// setup.failed for a non-zero exit, whose consumer makes the window need
// you. A run that had finished already records nothing.
func (d Deps) setupFinished(w http.ResponseWriter, r *http.Request) {
	var in wire.SetupFinished
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the setup run's end: %v", err))
		return
	}
	id, _, _, err := d.setupRunChecked(r)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	by, _ := actor.From(r.Context())
	var res report.Result
	err = d.inTx(r.Context(), func(tx *sql.Tx) error {
		res, err = report.FinishSetup(tx, id, in.Exit, d.now(), by, d.Logf)
		return err
	})
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	report.After(d.Store, res, d.setIcon(), d.Logf)
	d.wake()
	d.reply(w, wire.Said{}, nil)
}

// setupRetry is POST /v1/setup/{id}/retry, r in the setup window after
// run id failed: when task/setup lets the caller, wispd begins the
// worktree's next run in the same window, and answers it as it starts
// (startRun). Run id must have ended and still be its worktree's latest,
// so a second retry of it, as from a second window, begins nothing.
func (d Deps) setupRetry(w http.ResponseWriter, r *http.Request) {
	cfg, lines, ok := d.requestConfig(w)
	if !ok {
		return
	}
	id, run, wt, err := d.setupRunChecked(r)
	if err == nil {
		err = d.retryable(id, run, wt)
	}
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	next, err := resume.BeginSetup(d.Store, wt, d.logErr)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	script, err := d.startRun(r.Context(), cfg, next, wt, run.PaneID)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	d.reply(w, wire.SetupRun{ID: string(next), DisplayID: next.DisplayID(), SetupScript: script}, nil)
}

// retryable checks that run id of wt has ended and is wt's latest.
func (d Deps) retryable(id runs.ID, run *runs.Run, wt *task.Worktree) error {
	if !run.Finished() {
		return errs.New(errs.Conflict, "setup run %s hasn't ended", id.DisplayID())
	}
	latest, err := runs.Latest(d.Store, wt.ID)
	if err != nil {
		return err
	}
	if latest == nil || latest.ID != id {
		return errs.New(errs.Conflict, "setup run %s isn't %s's latest: it was retried already", id.DisplayID(), wt.Address())
	}
	return nil
}

// setupClosed is POST /v1/setup/{id}/closed, q in the setup window after
// run id failed: when task/setup lets the caller, wispd clears the
// window's status.
func (d Deps) setupClosed(w http.ResponseWriter, r *http.Request) {
	id, run, _, err := d.setupRunChecked(r)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	var ch report.Changed
	if run.PaneID != "" {
		err = d.inTx(r.Context(), func(tx *sql.Tx) error {
			ch, err = report.SetRunStatus(tx, run.PaneID, status.Change{Status: status.None, SetupRunID: id.Qid()}, d.Logf)
			return err
		})
	}
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.redraw(ch)
	d.wake()
	d.reply(w, wire.Said{}, nil)
}

// setupRun is the setup run the path's id names, by its qid or display
// id, and its worktree. A run that isn't there, or whose worktree is in
// no task, is gone (its worktree was removed): a conflict, which the
// process running it doesn't try again for, saying as before wispd
// recorded runs: setup run <id>: sql: no rows in result set.
func (d Deps) setupRun(r *http.Request) (runs.ID, *runs.Run, *task.Worktree, error) {
	ref := r.PathValue("id")
	id, err := qid.ParseOf[qid.SetupRun](ref)
	if err != nil {
		if id, err = runs.ByDisplayID(d.Store.DB, ref); err == nil && id == "" {
			err = errs.New(errs.Conflict, "setup run %s: %w", ref, sql.ErrNoRows)
		}
		if err != nil {
			return "", nil, nil, err
		}
	}
	run, wt, err := report.RunWorktree(d.Store.DB, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = errs.New(errs.Conflict, "setup run %s: %w", id.DisplayID(), err)
	case err != nil && errs.CodeOf(err) == errs.NotFound:
		err = errs.New(errs.Conflict, "%w", err)
	}
	return id, run, wt, err
}

// setupRunChecked is setupRun, when task/setup lets the caller act on its
// task.
func (d Deps) setupRunChecked(r *http.Request) (runs.ID, *runs.Run, *task.Worktree, error) {
	id, run, wt, err := d.setupRun(r)
	if err == nil {
		err = check.Check(r.Context(), "task", "setup", check.Facts{Task: string(wt.TaskID)})
	}
	return id, run, wt, err
}

// inTx runs f in one transaction, committed when f succeeds.
func (d Deps) inTx(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := d.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// redraw redraws the icon of the window a status change changed.
func (d Deps) redraw(ch report.Changed) {
	if ch.Changed {
		report.RefreshIcon(d.Store, ch.Window, d.setIcon())
	}
}

// setIcon is how wispd sets a window's icon: the hooks applier's.
func (d Deps) setIcon() report.SetIcon {
	if d.Hooks == nil {
		return nil
	}
	return d.Hooks.SetIcon
}

// logErr logs a failure that doesn't fail the request.
func (d Deps) logErr(what string, err error) {
	if err != nil {
		d.logf("%s: %v", what, err)
	}
}

func (d Deps) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}
