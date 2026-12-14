package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/wire"
)

// wisp migrate is a client of these: it reads the plan, finishes the
// undos under way, moves each task in a run of its own, one at a time
// (migrate's runs are OneAtATime), and moves the old trash. task/migrate
// refuses every agent, at each.

// migrateDeps are migrate's Deps for a request under cfg: a run under
// way is one this wispd has, or a live process runs (going).
func (d Deps) migrateDeps(cfg compose.Config) migrate.Deps {
	return migrate.Deps{Store: d.Store, Config: compose.MigrateConfig(cfg), Logf: d.Logf, Procs: d.Procs, Going: d.going}
}

// mayMigrate checks task/migrate as the request's caller.
func mayMigrate(ctx context.Context) error {
	return check.Check(ctx, "task", "migrate", check.Facts{})
}

// migratePlan is GET /v1/migrate: what wisp migrate moves
// (migrate.PlanMoves), with a name parameter for each --name, read as
// the caller, whose tmux pane (the request's) says which task is its own.
// The config's warnings and --name's come first among its lines.
func (d Deps) migratePlan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := mayMigrate(ctx); err != nil {
		d.reply(w, nil, err)
		return
	}
	if d.LoadConfig == nil {
		d.reply(w, nil, errs.New(errs.Internal, "this wispd runs no workflows"))
		return
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	if ev, ok := caller.FromContext(ctx); ok && ev.TmuxSocket != "" && ev.TmuxPane != "" {
		ctx = stdio.WithEnv(ctx, []string{"TMUX=" + ev.TmuxSocket + ",0,0", "TMUX_PANE=" + ev.TmuxPane})
	}
	md := d.migrateDeps(cfg)
	moves, err := migrate.PlanMoves(ctx, md, r.URL.Query()["name"])
	if err != nil {
		d.replyAfter(w, configLines(warnings), err)
		return
	}
	p := wire.MigratePlan{Steps: []wire.MigrateStep{}, TasksDir: md.Config.Task.TasksDir, OldRoot: md.Config.Worktree.OldRoot,
		TrashDir: md.Config.TrashDir(), Trash: moves.Trash, Unmanaged: moves.Unmanaged,
		Lines: append(configLines(warnings), configLines(moves.Warnings)...)}
	for _, s := range moves.Steps {
		p.Steps = append(p.Steps, wire.MigrateStep{TaskID: string(s.TaskID), Task: s.Task, OldName: s.OldName, From: s.From, To: s.To,
			Folder: s.Folder, Skip: s.Skip, Live: s.Live, Finish: s.Finish, Renamed: s.Renamed, Own: s.Own, Undoing: s.Undoing})
		if s.Going != nil {
			p.Steps[len(p.Steps)-1].Going = s.Going.DisplayID
		}
	}
	d.reply(w, p, nil)
}

// migrateRun is POST /v1/migrate/run: one task's move, started as every
// task command is (startTask), with migrate.Prepare's checks and plan: a
// fresh run, or the run a migrate cut short, resumed. The task's migrate
// run under way, which Prepare finds or the start meets, is followed:
// another wisp migrate's, or one wispd resumed as it started. A check that fails
// before a run cut short that did something undoes that run first
// (migrate.CutShortError), its lines before the error. The config's
// warnings were said with the plan. A move of the caller's own task is
// InOwnSession: its stop switches the caller's terminal away.
func (d Deps) migrateRun(w http.ResponseWriter, r *http.Request) {
	var in wire.MigrateTask
	d.startTask(w, r, "migrate", &in, &in.RunCommand, func(ctx context.Context, cfg compose.Config, _ string) (plan, error) {
		id, err := task.ParseID(in.Task)
		if err != nil {
			return plan{SaidConfig: true}, errs.New(errs.Usage, "not a task's id: %s", in.Task)
		}
		p, err := migrate.Prepare(ctx, d.migrateDeps(cfg), migrate.Request{Task: id, Names: in.Names})
		var cut *migrate.CutShortError
		if errors.As(err, &cut) {
			lines, cerr := d.undoCutShort(ctx, cut.Run, runner.Command{Config: cfg, Verbose: in.Verbose, Env: in.Env})
			if cerr != nil {
				err = fmt.Errorf("%w; and undoing the migrate cut short (run %s): %v", cut.Err, cut.Run.DisplayID, cerr)
			}
			return plan{Lines: lines, SaidConfig: true}, err
		}
		return plan{Begin: p.Begin, Resume: p.Resume, Follow: p.Follow, FollowTaken: true, Lines: linesOf(p.Lines), After: linesOf(p.After),
			InOwnSession: p.InOwnSession, SaidConfig: true}, err
	})
}

// undoCutShort cancels got, a migrate run cut short, which undoes it
// (runner.Cancel), and waits for its end, giving the lines it said.
func (d Deps) undoCutShort(ctx context.Context, got run.Run, c runner.Command) ([]wire.Line, error) {
	if _, err := d.Runner.Cancel(ctx, got.ID, c); err != nil {
		return nil, err
	}
	return d.linesUntilEnd(ctx, got.ID)
}

// linesUntilEnd watches the run id to its end, giving the lines it said
// and its end's error.
func (d Deps) linesUntilEnd(ctx context.Context, id run.ID) ([]wire.Line, error) {
	ch, err := d.Runner.Watch(ctx, id)
	if err != nil {
		return nil, err
	}
	var lines []wire.Line
	var end *wire.End
	for u := range ch {
		if u.Line != "" {
			lines = append(lines, wire.Line{Text: u.Line, Stream: u.Stream})
		}
		if u.End != nil {
			end = u.End
		}
	}
	switch {
	case end == nil:
		return lines, errs.New(errs.Internal, "the watch of run %s stopped before its end", id.DisplayID())
	case end.Error != nil:
		return lines, end.Error
	}
	return lines, nil
}

// readRunCommand reads a request's wire.RunCommand, and loads the config
// for it, logging its warnings: wisp migrate's plan said them.
func (d Deps) readRunCommand(r *http.Request) (wire.RunCommand, compose.Config, error) {
	var in wire.RunCommand
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return in, compose.Config{}, errs.New(errs.Usage, "the request's body isn't a run command: %v", err)
	}
	if d.Runner == nil || d.LoadConfig == nil {
		return in, compose.Config{}, errs.New(errs.Internal, "this wispd runs no workflows")
	}
	cfg, warnings, err := d.LoadConfig()
	if err != nil {
		return in, cfg, err
	}
	d.logWarnings(warnings)
	return in, cfg, nil
}

// migrateUndo is POST /v1/migrate/undo: it takes on each migrate run
// whose undo is under way (migrate.Undoing): resumed, unless it is under
// way already (going), and answers them, Following, for the caller to
// follow to their ends, each saying so first, and saying it waits its
// turn when it does: the task is then as it was before the run, for a
// fresh one to move. One wispd can't resume says why, and its task is
// Stuck, for wisp migrate to skip.
func (d Deps) migrateUndo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := mayMigrate(ctx); err != nil {
		d.reply(w, nil, err)
		return
	}
	in, cfg, err := d.readRunCommand(r)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	undoing, err := migrate.Undoing(d.migrateDeps(cfg))
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	var done wire.MigrateDone
	c := runner.Command{Config: cfg, Verbose: in.Verbose, Env: in.Env}
	for _, h := range undoing {
		first := lineOn(fmt.Sprintf("wisp: finishing the undo of the %s of %s first (run %s)", h.Workflow, h.Task, h.DisplayID), false)
		if !d.going(h) {
			if _, err := d.Runner.Resume(ctx, h.ID, c); err != nil && !d.Runner.Runs(h.ID) {
				done.Lines = append(done.Lines, first, lineOn(fmt.Sprintf("wisp: %s: %v", h.Task, err), false))
				done.Stuck = append(done.Stuck, string(h.TaskID))
				continue
			}
		}
		queued, waiting := d.waiting(h.ID, h.Workflow)
		done.Undos = append(done.Undos, wire.MigrateUndo{TaskID: string(h.TaskID), Task: h.Task,
			Run: wire.Started{ID: string(h.ID.Qid()), DisplayID: h.DisplayID, Lines: append([]wire.Line{first}, waiting...),
				Queued: queued, Following: true}})
	}
	d.reply(w, done, nil)
}

// migrateTrash is POST /v1/migrate/trash: it moves the old trash's
// entries into the trash (migrate.MoveOldTrash), and starts the purge
// when any moved. A move that failed is a warning line.
func (d Deps) migrateTrash(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := mayMigrate(ctx); err != nil {
		d.reply(w, nil, err)
		return
	}
	in, cfg, err := d.readRunCommand(r)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	mc := compose.MigrateConfig(cfg)
	n, err := migrate.MoveOldTrash(mc)
	done := wire.MigrateDone{Moved: n}
	if err != nil {
		done.Lines = append(done.Lines, lineOn(fmt.Sprintf("wisp: warning: moving the old trash: %v", err), false))
	}
	if n > 0 {
		d.startPurge(stdio.WithEnv(ctx, in.Env), trash.Dirs(mc.Task.TasksDir, mc.Worktree.OldRoot))
	}
	d.reply(w, done, nil)
}
