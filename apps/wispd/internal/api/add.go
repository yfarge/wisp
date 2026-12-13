package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/wire"
)

// taskRoutes are the task commands wispd runs: POST /v1/tasks/add.
func (d Deps) taskRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{http.MethodPost + " " + wire.PathAddTask: d.addTask}
}

// addTask is POST /v1/tasks/add, wisp add: it checks and plans the add as
// the caller, in the caller's folder (the Wisp-Cwd header), with the
// config loaded for the request (add.Prepare), starts its run with the
// caller's environment (runner.Start), and answers wire.Started, with
// the lines Prepare said and the session to attach to once the run
// completes. An add with nothing to run answers NoRun, with its lines.
// Each add also empties the trash, in the background, finishing what a
// remove left (trash.Purge).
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
	go d.purge(add.TrashDirs(acfg))
	p, err := add.Prepare(r.Context(), d.Store, acfg, add.Request{Name: in.Name, Base: in.Base, About: in.About,
		Brief: in.Brief, Repos: in.Repos, NoAttach: in.NoAttach}, r.Header.Get(wire.HeaderCwd))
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
	id, err := d.Runner.Start(r.Context(), p.Begin, runner.Command{Config: cfg, Verbose: in.Verbose})
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	d.reply(w, wire.Started{ID: string(id.Qid()), DisplayID: id.DisplayID(), Lines: lines, Attach: p.Attach}, nil)
}

// purge empties each trash in turn (trash.Purge), logging what it says
// and what fails: another purge running finishes the job.
func (d Deps) purge(dirs []string) {
	log := logWriter(d.Logf)
	for _, dir := range dirs {
		if _, err := trash.Purge(dir, log); err != nil {
			fmt.Fprintf(log, "purging %s: %v\n", dir, err)
		}
	}
}

// logWriter writes each Write to logf, as one line.
type logWriter func(format string, args ...any)

func (l logWriter) Write(p []byte) (int, error) {
	if l != nil {
		l("%s", string(trimNewline(p)))
	}
	return len(p), nil
}

func trimNewline(p []byte) []byte {
	for len(p) > 0 && p[len(p)-1] == '\n' {
		p = p[:len(p)-1]
	}
	return p
}
