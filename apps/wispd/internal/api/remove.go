package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// removeTask is POST /v1/tasks/remove, wisp remove: it checks and plans
// the remove as the caller, in the caller's folder (the Wisp-Cwd header),
// with the config loaded for the request and the caller's environment,
// its terminal's, for its git and tmux reads (remove.Prepare), starts its
// run with that environment (runner.Start), and answers wire.Started,
// with the config's warnings (configLines) and the lines Prepare said. A
// run that holds the task is met as Start meets one (runner.Meet):
// interrupted, wispd resumes it, and the task is busy. A remove that
// closes the window its caller runs in answers InOwnSession, with the
// line that says the remove goes on in wispd last: the caller says the
// lines and leaves, rather than watch the run and die with its window.
func (d Deps) removeTask(w http.ResponseWriter, r *http.Request) {
	begun := time.Now()
	var in wire.RemoveTask
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the remove: %v", err))
		return
	}
	if d.Runner == nil || d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	ctx := stdio.WithEnv(r.Context(), in.Env)
	cmd := runner.Command{Config: cfg, Verbose: in.Verbose}
	p, err := remove.Prepare(ctx, d.Store, compose.RemoveConfig(cfg), remove.Request{Ref: in.Ref, Force: in.Force,
		AllowUnpushed: in.AllowUnpushed, DeleteBranch: in.DeleteBranch}, r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	if err == nil {
		err = d.startInTime(r, begun, "wisp remove")
	}
	lines := configLines(warnings)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	for _, l := range p.Lines {
		lines = append(lines, lineOn(l.Text, l.Stdout))
	}
	p.Begin.Env = in.Env
	id, err := d.Runner.Start(r.Context(), p.Begin, cmd)
	if err != nil {
		d.replyAfter(w, configLines(warnings), err)
		return
	}
	started := wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: lines, InOwnSession: p.InOwnSession}
	if p.InOwnSession {
		started.Lines = append(started.Lines, lineOn("wisp: remove goes on in wispd: wisp workflow show "+id.DisplayID(), false))
	}
	d.reply(w, started, nil)
}
