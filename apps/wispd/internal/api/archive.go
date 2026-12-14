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
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// archiveTask is POST /v1/tasks/archive, wisp archive: it checks and
// plans the archive as the caller, in the caller's folder (the Wisp-Cwd
// header), with the config loaded for the request and the caller's
// environment, its terminal's, for its tmux reads (archive.Prepare),
// starts its run with that environment (runner.Start), and answers
// wire.Started, after the config's warnings (configLines). A run that
// holds the task is met as Start meets one (runner.Meet): interrupted,
// wispd resumes it, and the task is busy. An archive from inside the
// session it stops answers InOwnSession, with the line that says the
// archive goes on in wispd: the caller says it and leaves, rather than
// watch the run, whose stop switches its terminal away.
func (d Deps) archiveTask(w http.ResponseWriter, r *http.Request) {
	begun := time.Now()
	var in wire.ArchiveTask
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the archive: %v", err))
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
	p, err := archive.Prepare(ctx, d.Store, compose.ArchiveConfig(cfg), archive.Request{Ref: in.Ref}, r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	if err == nil {
		err = d.startInTime(r, begun, "wisp archive")
	}
	lines := configLines(warnings)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	p.Begin.Env = in.Env
	id, err := d.Runner.Start(r.Context(), p.Begin, cmd)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	started := wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: lines, InOwnSession: p.InOwnSession}
	if p.InOwnSession {
		started.Lines = append(started.Lines, lineOn("wisp: archive goes on in wispd: wisp workflow show "+id.DisplayID(), false))
	}
	d.reply(w, started, nil)
}
