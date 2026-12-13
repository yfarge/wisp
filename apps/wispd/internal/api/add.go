package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

// taskRoutes are the task commands wispd runs: POST /v1/tasks/add.
func (d Deps) taskRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{http.MethodPost + " " + wire.PathAddTask: d.addTask}
}

// addTask is POST /v1/tasks/add, wisp add: it checks and plans the add as
// the caller, in the caller's folder (the Wisp-Cwd header), with the
// config loaded for the request and the caller's environment for its git
// reads (add.Prepare), starts its run with that environment
// (runner.Start), and answers wire.Started, with the lines Prepare said
// and the session to attach to once the run completes. An add with
// nothing to run answers NoRun, with its lines. An unfinished add of a
// new task of the same name is met as Start meets a holder
// (runner.Meet): interrupted, wispd resumes it, and the task is busy.
// Each add also starts wisp _purge, finishing what a remove left in the
// trash (startPurge).
func (d Deps) addTask(w http.ResponseWriter, r *http.Request) {
	var in wire.AddTask
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the add: %v", err))
		return
	}
	if d.Runner == nil || d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	acfg := compose.AddConfig(cfg)
	ctx := stdio.WithEnv(r.Context(), in.Env)
	d.startPurge(ctx, add.TrashDirs(acfg))
	cmd := runner.Command{Config: cfg, Verbose: in.Verbose}
	p, err := add.Prepare(ctx, d.Store, acfg, add.Request{Name: in.Name, Base: in.Base, About: in.About,
		Brief: in.Brief, BriefGiven: in.BriefGiven, Repos: in.Repos, NoAttach: in.NoAttach}, r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	lines := make([]wire.Line, len(p.Lines))
	for i, l := range p.Lines {
		lines[i] = wire.Line{Text: l.Text, Stream: wire.StreamErr}
		if l.Stdout {
			lines[i].Stream = wire.StreamOut
		}
	}
	if p.NoRun {
		d.wake()
		d.reply(w, wire.Started{Lines: lines, NoRun: true}, nil)
		return
	}
	p.Begin.Env = in.Env
	id, err := d.Runner.Start(r.Context(), p.Begin, cmd)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.reply(w, wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: lines, Attach: p.Attach}, nil)
}

// startPurge starts wisp _purge, detached and at background priority
// (trash.PurgeCommand), with ctx's environment, the caller's, when a trash
// holds anything (trash.StartPurge), as the CLI did: it outlives the
// request and logs to purge.log, and another purge running finishes the
// job. A purge that can't start is logged; the next add tries again.
func (d Deps) startPurge(ctx context.Context, dirs []string) {
	bg := stdio.WithEnv(context.Background(), stdio.Env(ctx))
	err := trash.StartPurge(dirs, func() error {
		lookPath := func(file string) (string, error) { return stdio.LookPath(bg, file) }
		return process.SpawnDetached(bg, trash.PurgeCommand(process.Self(), lookPath))
	})
	if err != nil && d.Logf != nil {
		d.Logf("wispd: starting the purge: %v", err)
	}
}
