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
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// renameTask is POST /v1/tasks/rename, wisp rename: it checks and plans
// the rename as the caller, in the caller's folder (the Wisp-Cwd header),
// with the config loaded for the request and the caller's environment for
// its git and tmux reads (rename.Prepare), starts its run with that
// environment (runner.Start), and answers wire.Started, with the lines
// Prepare said after the config's warnings (configLines). A run that
// holds the task is met as Start meets one (runner.Meet): interrupted,
// wispd resumes it, and the task is busy.
func (d Deps) renameTask(w http.ResponseWriter, r *http.Request) {
	begun := time.Now()
	var in wire.RenameTask
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the rename: %v", err))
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
	p, err := rename.Prepare(ctx, d.Store, compose.RenameConfig(cfg), rename.Request{Ref: in.Ref, To: in.To, Branch: in.Branch},
		r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	if err == nil {
		err = d.startInTime(r, begun, "wisp rename")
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
	d.reply(w, wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: lines}, nil)
}
