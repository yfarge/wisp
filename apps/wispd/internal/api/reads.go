package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// tasks is GET /v1/tasks: every task's Item, assembled at Now, in
// Assemble's order. The client filters, as wisp list does.
func (d Deps) tasks(w http.ResponseWriter, r *http.Request) {
	items, err := d.items(r)
	if err != nil {
		d.reply(w, nil, errs.New(errs.Internal, "failed to list tasks: %w", err))
		return
	}
	out := wire.Tasks{Tasks: make([]wire.Task, 0, len(items))}
	for _, it := range items {
		out.Tasks = append(out.Tasks, TaskOf(it))
	}
	d.reply(w, out, nil)
}

// task is GET /v1/tasks/{ref}: the Item of the task ref names, as wisp
// info resolves it (task.Resolve), from the caller's Wisp-Cwd and, for no
// ref, the session of its Wisp-Tmux-Pane on its Wisp-Tmux-Socket. A ref
// holds a / for one worktree, so it is the rest of the path, decoded, not
// a path value.
func (d Deps) task(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimPrefix(r.URL.Path, wire.PathTask)
	session := ""
	if ev, ok := caller.FromContext(r.Context()); ok && ref == "" && ev.TmuxPane != "" {
		session = d.Session(ev.TmuxSocket, ev.TmuxPane)
	}
	t, err := d.resolve(r.Context(), ref, r.Header.Get(wire.HeaderCwd), session)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	items, err := d.items(r)
	if err != nil {
		d.reply(w, nil, errs.New(errs.Internal, "reading %s: %w", t.Name(), err))
		return
	}
	it, err := infoItem(items, t)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	out := wire.TaskInfo{Task: TaskOf(it)}
	if t.Worktree != nil {
		out.Worktree = string(t.Worktree.ID)
	}
	d.reply(w, out, nil)
}

// resolve is task.Resolve in one read-only transaction, so it reads the
// database at one moment.
func (d Deps) resolve(ctx context.Context, ref, cwd, session string) (task.Target, error) {
	return d.resolveIn(ctx, d.Config(), ref, cwd, session)
}

// resolveIn is resolve under cfg, a config read for the request.
func (d Deps) resolveIn(ctx context.Context, cfg compose.Config, ref, cwd, session string) (task.Target, error) {
	tx, err := d.Store.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return task.Target{}, err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	return task.Resolve(tx, cfg.Task.TasksDir, ref, cwd, session)
}

// items gathers every fact and assembles the items at Now.
func (d Deps) items(r *http.Request) ([]view.Item, error) {
	f, err := d.Composer.Gather(r.Context())
	if err != nil {
		return nil, err
	}
	return view.Assemble(f, d.Now()), nil
}

// infoItem is the Item of t's task. Resolve found t before Gather read
// items, so its task, or the worktree it names, may have been removed in
// between: then it isn't found, as Resolve says.
func infoItem(items []view.Item, t task.Target) (view.Item, error) {
	for _, it := range items {
		if it.ID != string(t.Task.ID) {
			continue
		}
		if t.Worktree != nil && !slices.ContainsFunc(it.Repos, func(r view.RepoRow) bool { return r.ID == string(t.Worktree.ID) }) {
			return view.Item{}, errs.New(errs.NotFound, "%s has no %s worktree", t.Task.Name, t.Worktree.RepoName)
		}
		return it, nil
	}
	return view.Item{}, errs.New(errs.NotFound, "no task called %s", t.Task.Name)
}

// runs is GET /v1/runs: the unfinished runs, and with ?all=1 the ended
// ones too, newest first. A running or undoing run whose owner is gone
// reads as interrupted.
func (d Deps) runs(w http.ResponseWriter, r *http.Request) {
	rs, err := run.List(d.Store.DB, r.URL.Query().Get("all") == "1")
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	out := wire.Runs{Runs: make([]wire.Run, 0, len(rs))}
	for _, x := range rs {
		out.Runs = append(out.Runs, runner.RunOf(x, run.Interrupted(x, d.Alive)))
	}
	d.reply(w, out, nil)
}

// run is GET /v1/runs/{id}: the run id names, by its qid or display id.
// With ?watch it is the run's updates instead (watch).
func (d Deps) run(w http.ResponseWriter, r *http.Request) {
	x, err := run.Find(d.Store.DB, strings.TrimPrefix(r.URL.Path, wire.PathRun))
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	if r.URL.Query().Has("watch") {
		d.watch(w, r, x.ID)
		return
	}
	got := runner.RunOf(x, run.Interrupted(x, d.Alive))
	if d.Runner != nil {
		got.Result = d.Runner.Result(x)
	}
	d.reply(w, got, nil)
}

// watch streams the run id's updates (runner.Watch), newline-delimited
// JSON, each flushed as it comes, until the last or the client goes. A
// stream that stops without an end was cut short: the client reads it
// again.
func (d Deps) watch(w http.ResponseWriter, r *http.Request, id run.ID) {
	if d.Runner == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	updates, err := d.Runner.Watch(r.Context(), id)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	flush := http.NewResponseController(w)
	// The headers go at once: a watch may wait long for its first update,
	// as one of a run released for a restart does.
	if flush.Flush() != nil {
		return
	}
	enc := json.NewEncoder(w)
	for u := range updates {
		if enc.Encode(u) != nil || flush.Flush() != nil {
			return // the client went; the watch ends with r's context
		}
	}
}

// doctor is GET /v1/doctor: wispd's version and schema, its parked runs
// and its interrupted ones, the event consumers that are failing, and
// why config.toml doesn't decode, when it doesn't.
func (d Deps) doctor(w http.ResponseWriter, r *http.Request) {
	rs, err := run.List(d.Store.DB, false)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	out := wire.Doctor{Version: d.Version, Schema: d.Schema, Parked: []wire.Run{}, Interrupted: []wire.Run{}, Consumers: []wire.Consumer{}}
	for _, x := range rs {
		switch wr := runner.RunOf(x, run.Interrupted(x, d.Alive)); wr.State {
		case string(run.Parked):
			out.Parked = append(out.Parked, wr)
		case wire.RunInterrupted:
			out.Interrupted = append(out.Interrupted, wr)
		}
	}
	if d.Failing != nil {
		for _, f := range d.Failing() {
			out.Consumers = append(out.Consumers, wire.Consumer{Name: f.Consumer, FailingSince: f.Since, Error: f.Error})
		}
	}
	if d.ConfigError != nil {
		if e := d.ConfigError(); e != "" {
			out.Config = &wire.ConfigError{Error: e}
		}
	}
	d.reply(w, out, nil)
}
