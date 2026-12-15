package command

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/wire"
)

const migrateUsage = "usage: wisp migrate [--yes] [--name <old>=<new>]…"

// RunMigrate is `wisp migrate [--yes]`: it moves every lone worktree and
// task from the old layout into tasks_dir. Without --yes it prints the
// plan (wispd's: GET /v1/migrate) and changes nothing. With it, wispd
// first takes on the migrate runs whose undo is under way, which this
// follows to their ends, and their tasks move in fresh runs (POST
// /v1/migrate/undo); then each task moves in a run of the migrate
// workflow in wispd (POST /v1/migrate/run), which this watches to its
// end, one at a time, as planned. wispd executes one migrate run at a
// time: a run started while another executes waits its turn, and this
// says so. A task whose run is under way already, another wisp migrate's
// or one wispd resumed as it started, is followed to that run's end, then
// asked for again. The task this runs in moves last, and goes on in wispd
// unwatched: its stop switches this terminal away. The old trash then
// moves into the trash (POST /v1/migrate/trash).
//
// A Ctrl-C asks wispd to cancel the run in hand, which undoes it before
// its records move; a second one, a hang-up or a shutdown stops watching,
// and the run goes on in wispd. A run this follows, which it didn't
// start, is never cancelled: any signal stops watching. Either way the
// migrate stops once that run is done with: the tasks after it wait for
// the next wisp migrate.
func RunMigrate(args []string) error {
	args, yes := takeFlag(args, "--yes")
	args, names, ok := takeValues(args, "--name")
	if !ok || len(args) != 0 {
		return errs.UsageText(migrateUsage)
	}
	if err := policycheck.CheckActor(caller(), "task", "migrate", policycheck.Facts{}); err != nil {
		return err
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}

	// One relay for the whole migrate: a signal goes to the run in hand
	// (watchCommand), and ends the migrate once that run is done with.
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	toRun := make(chan os.Signal, 4)
	var signalled atomic.Bool
	go func() {
		for sig := range sigs {
			signalled.Store(true)
			select {
			case toRun <- sig:
			default:
			}
		}
	}()

	stuck := map[string]bool{}
	if yes {
		if err := finishUndos(ctx, c, toRun, stuck); err != nil {
			return err
		}
		if signalled.Load() {
			return migrateStopped()
		}
	}
	plan, err := migratePlan(ctx, c, names)
	if err != nil {
		return err
	}
	for i, s := range plan.Steps {
		if stuck[s.TaskID] && s.Skip == "" && s.Undoing != "" {
			plan.Steps[i].Skip = fmt.Sprintf("its migrate run %[1]s is being undone, and the undo didn't finish: wisp workflow show %[1]s", s.Undoing)
		}
	}
	if len(plan.Steps) == 0 && len(plan.Trash) == 0 {
		fmt.Println("wisp: nothing to migrate")
		printUnmanaged(plan.OldRoot, plan.Unmanaged)
		if plan.OldRoot != "" {
			fmt.Printf("wisp: delete worktree_dir from %s\n", configPath())
		}
		return nil
	}
	printPlan(plan)
	if !yes {
		printUnmanaged(plan.OldRoot, plan.Unmanaged)
		fmt.Println("wisp: wisp migrate --yes moves them")
		return nil
	}

	cwd, _ := os.Getwd()
	var own *wire.MigrateStep
	failed, skipped, moved := 0, 0, 0
	for i := range plan.Steps {
		s := plan.Steps[i]
		switch {
		case s.Skip != "":
			skipped++
			continue
		case s.Own && !s.Finish:
			own = &plan.Steps[i] // last: this runs in its session
			continue
		}
		if signalled.Load() {
			return migrateStopped()
		}
		err := migrateTask(ctx, c, s, names, toRun)
		if signalled.Load() {
			return migrateStopped()
		}
		if err != nil {
			failed++
			if e, ok := errors.AsType[*errs.Error](err); !ok || !e.Quiet {
				fmt.Fprintf(os.Stderr, "wisp: %s: %v\n", s.OldName, err)
			}
			continue
		}
		if s.Finish {
			fmt.Printf("wisp: finished moving %s\n", s.Task)
		} else {
			moved++
			fmt.Printf("wisp: moved %s to %s\n", s.OldName, s.To)
		}
		if cwd == s.From || paths.Inside(cwd, s.From) {
			fmt.Printf("wisp: your shell's folder moved: cd %s\n", paths.Moved(cwd, s.From, s.To))
		}
	}
	if signalled.Load() {
		return migrateStopped()
	}
	var done wire.MigrateDone
	if err := postMigrate(ctx, c, wire.PathMigrateTrash, &done); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: moving the old trash: %v\n", err)
	}
	if done.Moved > 0 {
		fmt.Printf("wisp: moved %d %s from the old trash into %s\n", done.Moved, plural(done.Moved, "entry", "entries"), plan.TrashDir)
	}
	printUnmanaged(plan.OldRoot, plan.Unmanaged)
	if moved > 0 || own != nil {
		fmt.Println("wisp: if a repo uses mise, its moved worktrees may need mise trust again: mise trusts a folder by its path")
	}

	switch {
	case failed > 0:
		fmt.Fprintln(os.Stderr, "wisp: run wisp migrate again to finish what failed")
	case skipped > 0:
		fmt.Println("wisp: run wisp migrate again once the skipped ones can move")
	case plan.OldRoot != "" && own != nil:
		fmt.Printf("wisp: once %s has moved, everything is in %s: delete worktree_dir from %s\n", own.OldName, plan.TasksDir, configPath())
	case plan.OldRoot != "":
		fmt.Printf("wisp: everything is in %s: delete worktree_dir from %s\n", plan.TasksDir, configPath())
	}
	// Last: its stop switches this terminal away from the session this
	// runs in, and stops it.
	if own != nil {
		if _, err := startMigrate(ctx, c, *own, names); err != nil {
			return err
		}
	}
	if failed > 0 {
		return errs.Quiet(errs.Internal) // each failure is said above
	}
	return nil
}

// migratePlan is wispd's plan of wisp migrate, with names, its --name
// flags, said with the lines wispd answered first.
func migratePlan(ctx context.Context, c *client.Client, names []string) (wire.MigratePlan, error) {
	path := wire.PathMigrate
	if len(names) > 0 {
		path += "?" + url.Values{"name": names}.Encode()
	}
	var plan wire.MigratePlan
	err := c.Do(ctx, client.ReadBudget, http.MethodGet, path, nil, &plan)
	sayLines(err, plan.Lines)
	return plan, client.FromWire(err)
}

// finishUndos has wispd take on the migrate runs whose undo is under way
// (POST /v1/migrate/undo), and follows each to its end (watchCommand),
// with sigs as its signals, which only stop it watching. Once the undo
// has ended a run, cancelled or failed, it says the task goes on, to move
// in a fresh run; else the task is stuck, for the plan to skip, as is
// each wispd couldn't take on. A signal stops it.
func finishUndos(ctx context.Context, c *client.Client, sigs <-chan os.Signal, stuck map[string]bool) error {
	var done wire.MigrateDone
	if err := postMigrate(ctx, c, wire.PathMigrateUndo, &done); err != nil {
		return err
	}
	for _, id := range done.Stuck {
		stuck[id] = true
	}
	for _, u := range done.Undos {
		sayLines(nil, u.Run.Lines)
		stopped, werr := watchCommand(ctx, c, u.Run, sigs, os.Stdout, os.Stderr)
		if stopped {
			return nil
		}
		got, err := c.Run(ctx, client.ReadBudget, u.Run.ID)
		if err == nil && (got.State == wire.RunCancelled || got.State == wire.RunFailed) {
			fmt.Fprintf(os.Stderr, "wisp: the %s of %s is undone; going on\n", got.Workflow, u.Task)
			continue
		}
		if werr == nil {
			werr = errs.New(errs.Internal, "the undo of run %s didn't finish", u.Run.DisplayID)
		}
		fmt.Fprintf(os.Stderr, "wisp: %s: %v\n", u.Task, werr)
		stuck[u.TaskID] = true
	}
	return nil
}

// postMigrate posts this command's run command to path, wisp migrate's
// undo or trash, into done, and says the lines wispd answered.
func postMigrate(ctx context.Context, c *client.Client, path string, done *wire.MigrateDone) error {
	err := c.Do(ctx, client.StartBudget, http.MethodPost, path, runCommand(), done)
	sayLines(err, done.Lines)
	return client.FromWire(err)
}

// sayLines says lines, each on its stream, or, for err, the lines wispd
// said before it.
func sayLines(err error, lines []wire.Line) {
	if we, ok := errors.AsType[*wire.Error](err); ok {
		lines = we.Lines
	}
	for _, l := range lines {
		printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, os.Stdout, os.Stderr)
	}
}

// startMigrate starts s's move in wispd, and says the lines wispd
// answered. Of the caller's own task, the last says it goes on in wispd.
func startMigrate(ctx context.Context, c *client.Client, s wire.MigrateStep, names []string) (wire.Started, error) {
	var started wire.Started
	err := c.Do(ctx, client.StartBudget, http.MethodPost, wire.PathMigrateRun,
		wire.MigrateTask{RunCommand: runCommand(), Task: s.TaskID, Names: names}, &started)
	sayLines(err, started.Lines)
	return started, client.FromWire(err)
}

// migrateTask moves one task (s) in a run of the migrate workflow in
// wispd (startMigrate), and watches it to its end (watchCommand), with
// sigs as its signals. A run that waits for another wisp migrate's says
// so (wispd's line). Once the run completes, it says the lines wispd kept for then, as
// of a Claude Code you started yourself in the task's folder: it isn't
// wisp's to resume. A run of the task under way, which another wisp
// migrate started or wispd resumed as it started, is followed to its end
// (Started.Following), and the task is asked for again: what that run
// left is moved, and a task it moved has nothing left to migrate.
func migrateTask(ctx context.Context, c *client.Client, s wire.MigrateStep, names []string, sigs <-chan os.Signal) error {
	followed := false
	for {
		started, err := startMigrate(ctx, c, s, names)
		if followed && errs.CodeOf(err) == errs.NotFound {
			return nil // the run it followed moved it
		}
		if err != nil {
			return err
		}
		stopped, err := watchCommand(ctx, c, started, sigs, os.Stdout, os.Stderr)
		if started.Following && !stopped {
			followed = true
			continue
		}
		if err != nil {
			return err
		}
		for _, l := range started.After {
			printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, os.Stdout, os.Stderr)
		}
		return nil
	}
}

// migrateStopped says wisp migrate stopped, on a Ctrl-C, hang-up or
// shutdown, and is its error: the tasks left wait for the next run.
func migrateStopped() error {
	fmt.Fprintln(os.Stderr, "wisp: stopped; run wisp migrate again to move the rest")
	return errs.Quiet(errs.Internal)
}

// printPlan says what migrate moves, and what it skips and why. A task
// whose migrate run is being undone moves once the undo finishes.
func printPlan(plan wire.MigratePlan) {
	var moves, skips []string
	for _, s := range plan.Steps {
		if s.Skip != "" {
			skips = append(skips, fmt.Sprintf("  %s: %s", s.OldName, s.Skip))
			continue
		}
		line := fmt.Sprintf("  %s → %s", s.OldName, s.To)
		switch {
		case s.Finish && s.Going != "":
			line = fmt.Sprintf("  %s: finishing its move", s.Task)
		case s.Finish:
			line = fmt.Sprintf("  %s: finishing a move a run cut short", s.Task)
		}
		var notes []string
		switch {
		case s.Undoing != "":
			notes = append(notes, fmt.Sprintf("once the undo of its migrate run %s finishes", s.Undoing))
		case s.Going != "":
			notes = append(notes, fmt.Sprintf("its migrate run %s is under way: this follows it", s.Going))
		}
		switch {
		case s.Live && s.Finish:
			notes = append(notes, "its session starts again")
		case s.Live:
			notes = append(notes, "its session stops, and starts again once moved")
		}
		if s.Renamed {
			notes = append(notes, "as the task "+s.Task)
		}
		if s.Own && !s.Finish {
			notes = append(notes, "you're in it: it moves last, in the background")
		}
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, "; ") + ")"
		}
		moves = append(moves, line)
	}
	if len(moves) > 0 {
		fmt.Printf("wisp: moving into %s:\n%s\n", plan.TasksDir, strings.Join(moves, "\n"))
	}
	if len(skips) > 0 {
		fmt.Printf("wisp: skipping:\n%s\n", strings.Join(skips, "\n"))
	}
	if n := len(plan.Trash); n > 0 {
		fmt.Printf("wisp: %d %s in the old trash %s into %s\n", n, plural(n, "entry", "entries"), plural(n, "moves", "move"), plan.TrashDir)
	}
}

// printUnmanaged lists paths, what wisp doesn't manage in the old root.
func printUnmanaged(oldRoot string, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Printf("wisp: wisp doesn't manage these in %s, so they stay where they are:\n  %s\n", oldRoot, strings.Join(paths, "\n  "))
}

// takeValues removes each `flag value` (or flag=value) from args and
// returns the values; ok is false for a flag with no value.
func takeValues(args []string, flag string) (rest, values []string, ok bool) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == flag:
			if i+1 >= len(args) {
				return nil, nil, false
			}
			values = append(values, args[i+1])
			i++
		case strings.HasPrefix(a, flag+"="):
			values = append(values, strings.TrimPrefix(a, flag+"="))
		default:
			rest = append(rest, a)
		}
	}
	return rest, values, true
}

func configPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "wisp", "config.toml")
}
