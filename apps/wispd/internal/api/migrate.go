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

// migrateDeps are migrate's Deps for a request under cfg.
func (d Deps) migrateDeps(cfg compose.Config) migrate.Deps {
	return migrate.Deps{Store: d.Store, Config: compose.MigrateConfig(cfg), Logf: d.Logf, Procs: d.Procs}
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
	moves, err := migrate.PlanMoves(ctx, d.Store, md.Config, r.URL.Query()["name"])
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
	}
	d.reply(w, p, nil)
}

// migrateRun is POST /v1/migrate/run: one task's move, started as every
// task command is (startTask), with migrate.Prepare's checks and plan: a
// fresh run, or the run a migrate cut short, resumed. A check that fails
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
		return plan{Begin: p.Begin, Resume: p.Resume, Lines: linesOf(p.Lines), After: linesOf(p.After),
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

// migrateUndo is POST /v1/migrate/undo: it finishes each migrate run
// whose undo is under way (migrate.Undoing), in turn, saying so, with
// what the run says: the task is then as it was before the run, for a
// fresh one to move. A run wispd executes already is followed; any other
// is resumed. One that doesn't finish says why, and its task is Stuck,
// for wisp migrate to skip.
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
	say := func(format string, a ...any) {
		done.Lines = append(done.Lines, lineOn(fmt.Sprintf(format, a...), false))
	}
	c := runner.Command{Config: cfg, Verbose: in.Verbose, Env: in.Env}
	for _, h := range undoing {
		say("wisp: finishing the undo of the %s of %s first (run %s)", h.Workflow, h.Task, h.DisplayID)
		lines, err := d.finishUndo(ctx, h, c)
		done.Lines = append(done.Lines, lines...)
		if err != nil {
			say("wisp: %s: %v", h.Task, err)
			done.Stuck = append(done.Stuck, string(h.TaskID))
			continue
		}
		say("wisp: the %s of %s is undone; going on", h.Workflow, h.Task)
	}
	d.reply(w, done, nil)
}

// finishUndo takes h, a migrate run being undone, to its end: resumed
// (runner.Resume) unless wispd executes it already, then watched. It is
// nil once the undo has ended it, cancelled or failed.
func (d Deps) finishUndo(ctx context.Context, h run.Run, c runner.Command) ([]wire.Line, error) {
	if _, err := d.Runner.Resume(ctx, h.ID, c); err != nil && !d.executes(h.ID) {
		return nil, err
	}
	lines, err := d.linesUntilEnd(ctx, h.ID)
	if got, gerr := run.Get(d.Store.DB, h.ID); gerr == nil && (got.State == run.Cancelled || got.State == run.Failed) {
		return lines, nil
	}
	if err == nil {
		err = errs.New(errs.Internal, "the undo of run %s didn't finish", h.DisplayID)
	}
	return lines, err
}

// executes reports whether this wispd executes the run id.
func (d Deps) executes(id run.ID) bool {
	got, err := run.Get(d.Store.DB, id)
	return err == nil && got.Owner.PID != 0 && !run.Interrupted(got, d.Alive)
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
