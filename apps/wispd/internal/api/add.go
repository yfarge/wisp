package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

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

// taskRoutes are the task commands wispd runs: POST /v1/tasks/add,
// /v1/tasks/remove, /v1/tasks/archive and /v1/tasks/rename.
func (d Deps) taskRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		http.MethodPost + " " + wire.PathAddTask:     d.addTask,
		http.MethodPost + " " + wire.PathRemoveTask:  d.removeTask,
		http.MethodPost + " " + wire.PathArchiveTask: d.archiveTask,
		http.MethodPost + " " + wire.PathRenameTask:  d.renameTask,
	}
}

// addTask is POST /v1/tasks/add, wisp add: it checks and plans the add as
// the caller, in the caller's folder (the Wisp-Cwd header), with the
// config loaded for the request and the caller's environment for its git
// reads (add.Prepare), starts its run with that environment
// (runner.Start), and answers wire.Started, with the lines Prepare said
// and the session to attach to once the run completes, after the
// config's warnings (configLines). An add with nothing to run answers
// NoRun, with its lines. An unfinished add of a
// new task of the same name is met as Start meets a holder
// (runner.Meet): interrupted, wispd resumes it, and the task is busy.
// Each add also starts wisp _purge, finishing what a remove left in the
// trash (startPurge).
func (d Deps) addTask(w http.ResponseWriter, r *http.Request) {
	begun := time.Now()
	var in wire.AddTask
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the add: %v", err))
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
	acfg := compose.AddConfig(cfg)
	ctx := stdio.WithEnv(r.Context(), in.Env)
	d.startPurge(ctx, trash.Dirs(acfg.Task.TasksDir, acfg.Worktree.OldRoot))
	cmd := runner.Command{Config: cfg, Verbose: in.Verbose}
	p, err := add.Prepare(ctx, d.Store, acfg, add.Request{Name: in.Name, Base: in.Base, About: in.About,
		Brief: in.Brief, BriefGiven: in.BriefGiven, Repos: in.Repos, NoAttach: in.NoAttach}, r.Header.Get(wire.HeaderCwd))
	if busy, ok := errors.AsType[*run.BusyError](err); ok {
		err = d.Runner.Meet(ctx, busy.Holder, cmd)
	}
	lines := configLines(warnings)
	if err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	for _, l := range p.Lines {
		lines = append(lines, lineOn(l.Text, l.Stdout))
	}
	if p.NoRun {
		d.wake()
		d.reply(w, wire.Started{Lines: lines, NoRun: true}, nil)
		return
	}
	if err := d.startInTime(r, begun, "wisp add"); err != nil {
		d.replyAfter(w, configLines(warnings), err)
		return
	}
	p.Begin.Env = in.Env
	id, err := d.Runner.Start(r.Context(), p.Begin, cmd)
	if err != nil {
		d.replyAfter(w, configLines(warnings), err)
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

// configLines are the config's warnings, each a line on stderr, as a
// command that read config.toml itself said them.
func configLines(warnings []string) []wire.Line {
	lines := make([]wire.Line, 0, len(warnings))
	for _, w := range warnings {
		lines = append(lines, lineOn(w, false))
	}
	return lines
}

// lineOn is text as a line on stdout, or else stderr.
func lineOn(text string, stdout bool) wire.Line {
	if stdout {
		return wire.Line{Text: text, Stream: wire.StreamOut}
	}
	return wire.Line{Text: text, Stream: wire.StreamErr}
}

// startInTime is nil while a command that wispd began reading at begun
// may still start its run: within StartWithin (wire.StartWithin when 0),
// its caller still waiting. Past that its client may have given up, so
// wispd starts nothing, and says so: the client waits longer
// (client.StartBudget), and has the error.
func (d Deps) startInTime(r *http.Request, begun time.Time, command string) error {
	limit := d.StartWithin
	if limit == 0 {
		limit = wire.StartWithin
	}
	if r.Context().Err() != nil || time.Since(begun) > limit {
		return errs.New(errs.Internal, "%s's checks took longer than %s, so wispd started nothing: run it again", command, limit)
	}
	return nil
}

// replyAfter answers err, with lines, the config's warnings, said before
// it, as the command said them before its own error.
func (d Deps) replyAfter(w http.ResponseWriter, lines []wire.Line, err error) {
	err = d.Store.Explain(err)
	code := errs.CodeOf(err)
	writeJSON(w, statusOf(code), wire.Error{Code: string(code), Message: err.Error(), Lines: lines})
}

// logWarnings logs the config's warnings, for a request that says
// nothing of them.
func (d Deps) logWarnings(warnings []string) {
	for _, w := range warnings {
		if d.Logf != nil {
			d.Logf("%s", w)
		}
	}
}
