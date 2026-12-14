package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-orchestration/rename"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Workflows run in-process until the daemon (7b): the command that starts
// a run executes it in the foreground (runForeground), or hands it off to
// a detached `wisp _run` when the run would stop the session the command
// runs in (handOff). A run cut short is finished by the next command that
// needs its task (startRun), in a foreground `wisp _run` (resumeInChild).

// testWorkflows are the workflows a test build adds, and hidden its
// commands (workflow_test_wisptest.go). Both are empty in wisp itself.
var (
	testWorkflows []func(st *sqlite.Store, cfg *config.Config) run.Workflow
	hidden        = map[string]func(args []string) error{}
)

// Hidden is the command name runs when main.go's switch doesn't know it:
// the test build's _test-run. wisp itself has none.
func Hidden(name string) (func(args []string) error, bool) {
	f, ok := hidden[name]
	return f, ok
}

// addWorkflow is add as the CLI's registry holds it: wispd runs wisp
// add, and the CLI finishes only a run of it cut short before 7b-4.
func addWorkflow(st *sqlite.Store, cfg *config.Config) run.Workflow {
	s := cfg.Sections()
	return add.Workflow(add.Deps{Store: st, Exe: process.Self(), Logf: hookLogf,
		Config: add.Config{Task: s.Task, Worktree: s.Worktree, Repo: s.Repo, Setup: s.Setup, Session: s.Session, Agent: s.Agent}})
}

// removeWorkflow is remove as the CLI's registry holds it: wispd runs
// wisp remove, and the CLI finishes only a run of it cut short before
// 7b-4. Its snapshots read and register panes as the CLI does
// (captureSnapshots).
func removeWorkflow(st *sqlite.Store, cfg *config.Config) run.Workflow {
	s := cfg.Sections()
	return remove.Workflow(remove.Deps{Store: st, Exe: process.Self(), Logf: hookLogf, Capturer: cliCapturer(st),
		Config: remove.Config{Task: s.Task, Worktree: s.Worktree, Repo: s.Repo, Setup: s.Setup, Session: s.Session, Agent: s.Agent}})
}

// archiveWorkflow is archive as the CLI's registry holds it: wispd runs
// wisp archive, and the CLI finishes only a run of it cut short before
// 7b-4. Its snapshots read and register panes as the CLI does.
func archiveWorkflow(st *sqlite.Store) run.Workflow {
	return archive.Workflow(archive.Deps{Store: st, Capturer: cliCapturer(st)})
}

// renameWorkflow is rename as the CLI's registry holds it: wispd runs
// wisp rename, and the CLI finishes only a run of it cut short before
// 7b-4.
func renameWorkflow(st *sqlite.Store, cfg *config.Config) run.Workflow {
	s := cfg.Sections()
	return rename.Workflow(rename.Deps{Store: st, Logf: hookLogf,
		Config: rename.Config{Task: s.Task, Repo: s.Repo, Setup: s.Setup}})
}

// workflows is the registry every command uses: add, remove, migrate,
// archive and rename.
func workflows(st *sqlite.Store, cfg *config.Config) *run.Registry {
	ws := []run.Workflow{addWorkflow(st, cfg), removeWorkflow(st, cfg),
		migrate.Workflow(migrateConfig(st, cfg), migrateSteps(st, cfg)), archiveWorkflow(st), renameWorkflow(st, cfg)}
	for _, w := range testWorkflows {
		ws = append(ws, w(st, cfg))
	}
	return run.NewRegistry(ws...)
}

// self is this process as a run's owner: its pid and its start time, read
// from ps once. The engine claims a run only with both, so another
// process can tell when this one has stopped.
var self = sync.OnceValues(func() (run.Owner, error) {
	pid := os.Getpid()
	started, err := process.Started(pid)
	if err != nil {
		return run.Owner{}, errs.New(errs.Internal, "reading this process's start time: %w", err)
	}
	if started == "" {
		return run.Owner{}, errs.New(errs.Internal, "ps gave no start time for this process (pid %d)", pid)
	}
	return run.Owner{PID: pid, Started: started}, nil
})

// newEngine is the engine over st, owned by this process, its lines going
// to out. It fails when ps can't give this process's start time: a run
// claimed without it could be claimed again while this process runs it.
func newEngine(st *sqlite.Store, cfg *config.Config, out io.Writer) (*run.Engine, error) {
	me, err := self()
	if err != nil {
		return nil, err
	}
	return run.New(st, workflows(st, cfg), run.Options{
		Self:   me,
		Alive:  ownerAlive,
		Scope:  runScope,
		Out:    out,
		Stdout: os.Stdout,
	}), nil
}

// ownerAlive reports whether a run's owner still runs. An error is "can't
// tell": the owner counts as live.
func ownerAlive(w run.Owner) (bool, error) { return process.Alive(w.PID, w.Started) }

// runScope is a run's caller's scope, worked out again: an agent's task
// and its sub tasks, and none for the user.
func runScope(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
	if a.Kind != actor.Agent || a.TaskID == "" {
		return actor.Scope{}, nil
	}
	id, err := task.ParseID(a.TaskID)
	if err != nil {
		logErr("reading the run's caller's task", err) // an empty scope: the agent may act on nothing
		return actor.Scope{}, nil
	}
	return subtasks.Scope(q, id)
}

// startRun starts a run as by, owned by this process: execute it here
// (runForeground) or hand it off (handOff), since once this process stops
// it reads as interrupted. b.Env, when nil,
// is this process's environment. A held lock is Decision 12's and 14's:
// an interrupted holder is finished first, in resumeInChild, when by is
// the user or the holder's own caller, and is a conflict otherwise; a
// busy or parked holder is Start's error.
func startRun(ctx context.Context, st *sqlite.Store, cfg *config.Config, by actor.Actor, b run.Begin) (run.Run, error) {
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return run.Run{}, err
	}
	if b.Env == nil {
		b.Env = os.Environ()
	}
	ctx = actor.With(ctx, by)
	r, err := e.Start(ctx, b)
	var busy *run.BusyError
	if !errors.As(err, &busy) || !busy.Interrupted {
		return r, err
	}
	if err := finishInterrupted(by, busy.Holder); err != nil {
		return run.Run{}, err
	}
	return e.Start(ctx, b)
}

// meetHolder is what a new run does about h, an unfinished run that holds
// what it needs, as Start would meet it (Decisions 12 and 14): a parked
// h is a *run.ParkedError, one whose owner runs a *run.BusyError, and an
// interrupted one is finished first (finishInterrupted). nil means h is
// finished.
func meetHolder(by actor.Actor, h run.Run) error {
	switch {
	case h.State == run.Parked:
		return &run.ParkedError{Run: h, Held: true}
	case !run.Interrupted(h, ownerAlive):
		return &run.BusyError{Holder: h}
	}
	return finishInterrupted(by, h)
}

// finishInterrupted finishes h, an interrupted run, in resumeInChild,
// saying so, when by is the user or h's own caller; anyone else gets a
// conflict naming who started it. A run cut short while it was undone
// finishes its undo (finishUndo).
func finishInterrupted(by actor.Actor, h run.Run) error {
	if !mayFinish(by, h.Caller) {
		return errs.New(errs.Conflict, "%s has an unfinished %s started by %s; ask the user", h.Task, h.Workflow, callerName(h.Caller))
	}
	if h.Undo {
		return finishUndo(h)
	}
	fmt.Fprintf(os.Stderr, "wisp: finishing the %s of %s that was cut short (run %s)\n", h.Workflow, h.Task, h.DisplayID)
	return resumeInChild(h)
}

// finishUndo finishes h, a run whose undo is under way (Run.Undo), in
// resumeInChild, saying so first. The run then ends cancelled, or failed
// for a failure's undo, and no longer holds its task: what it did is
// undone, and a last line says the command goes on, so the child's
// "cancelled" line doesn't read as the command's error. Parked again, or
// anything else, is the error.
func finishUndo(h run.Run) error {
	fmt.Fprintf(os.Stderr, "wisp: finishing the undo of the %s of %s first (run %s)\n", h.Workflow, h.Task, h.DisplayID)
	if err := undoneInChild(h); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wisp: the %s of %s is undone; going on\n", h.Workflow, h.Task)
	return nil
}

// undoneInChild runs h in resumeInChild, and is nil once its undo has
// ended it: runInChild takes a cancelled end for a failure, so the run's
// state is read after.
func undoneInChild(h run.Run) error {
	err := resumeInChild(h)
	if err == nil || errs.CodeOf(err) == errs.Parked {
		return err
	}
	st, serr := openCurrent()
	if serr != nil {
		return err
	}
	defer st.Close()
	if got, gerr := run.Get(st.DB, h.ID); gerr == nil && (got.State == run.Cancelled || got.State == run.Failed) {
		return nil
	}
	return err
}

// mayFinish reports whether by may finish a run caller started: the user
// may, and so may the same caller, by kind and task (its pane may differ).
func mayFinish(by, caller actor.Actor) bool {
	return by.Kind == actor.User || (by.Kind == caller.Kind && by.TaskID == caller.TaskID)
}

// callerName is who started a run, as a conflict names them.
func callerName(a actor.Actor) string {
	switch {
	case a.Kind == actor.User:
		return "the user"
	case a.Task != "":
		return "an agent of " + a.Task
	}
	return "an agent"
}

// runForeground executes a run here. The first SIGINT (Ctrl-C) is Cancel
// and the second Park; then Go's default handling comes back, so a third
// ends the process and leaves the run interrupted. SIGHUP and SIGTERM are
// Release.
func runForeground(ctx context.Context, e *run.Engine, id run.ID) (run.Run, error) {
	got := make(chan os.Signal, 4)
	signal.Notify(got, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(got)
	sig := make(chan run.Signal, 4)
	done := make(chan struct{})
	defer close(done)
	go relaySignals(got, sig, done, func() { signal.Reset(os.Interrupt) })
	return e.Execute(ctx, id, sig)
}

// relaySignals turns the process's signals into the engine's until done:
// SIGINT into Cancel, then Park, after which it calls defaultInterrupt;
// SIGHUP and SIGTERM into Release.
func relaySignals(in <-chan os.Signal, out chan<- run.Signal, done <-chan struct{}, defaultInterrupt func()) {
	interrupts := 0
	for {
		var s os.Signal
		select {
		case <-done:
			return
		case s = <-in:
		}
		r := run.Release
		if s == os.Interrupt {
			interrupts++
			r = run.Cancel
			if interrupts > 1 {
				r = run.Park
				defaultInterrupt()
			}
		}
		select {
		case out <- r:
		case <-done:
			return
		}
	}
}

// runsLog is the detached runs' log.
func runsLog() string { return stateLog("runs.log") }

// spawnRun is how handOff spawns `wisp _run`: spawnDetached, which a test
// replaces so it never starts the test binary.
var spawnRun = spawnDetached

// handOff releases a run this process owns from Start, so the child may
// claim it, runs it in a detached `wisp _run` (detach), and says which
// run goes on there (Decision 26). A run it fails to spawn reads as
// interrupted, and the next command finishes it. remove hands off;
// migrate and archive release and detach themselves, as each says what
// it does in its own words (Decision 27 for archive).
func handOff(e *run.Engine, r run.Run) error {
	if err := e.Release(r.ID); err != nil {
		return err
	}
	if err := detach(r); err != nil {
		return err
	}
	fmt.Printf("wisp: finishing in the background: wisp workflow show %s (log: %s)\n", r.DisplayID, runsLog())
	return nil
}

// detach spawns `wisp _run <id> --detached` in a session of its own, with
// the run's environment, its secrets and no agent's variables, as
// ResumeEnv gives them, its output appended to runs.log. The run is free
// to claim: no process owns it.
func detach(r run.Run) error {
	env := run.ResumeEnv(r.Env, os.Environ())
	if err := spawnRun([]string{"_run", string(r.ID), "--detached"}, env, runsLog()); err != nil {
		return errs.New(errs.Internal, "starting the %s of %s in the background: %w", r.Workflow, r.Task, err)
	}
	return nil
}

// resumeInChild is how a command finishes a run in a child: runInChild.
// Tests replace it, so an in-process test never runs the test binary as
// `wisp _run`.
var resumeInChild = runInChild

// runInChild runs `wisp _run <id>` in the foreground, with the run's
// environment as ResumeEnv gives it, and waits. The terminal's signals
// reach the child, which acts on them; this process ignores them while it
// waits. It reads the run's state after: a completed run is nil. A child
// that failed has said why, so its failure is errs.Quiet; one that exited
// 0 without finishing the run (a background command stops quietly when
// ws's state can't be moved) is an error saying so.
func runInChild(r run.Run) error {
	ignored := make(chan os.Signal, 1)
	signal.Notify(ignored, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	childErr := process.RunSelfAttached([]string{"_run", string(r.ID)}, run.ResumeEnv(r.Env, os.Environ()))
	signal.Stop(ignored)

	st, err := openCurrent()
	if err != nil {
		return err
	}
	defer st.Close()
	got, err := run.Get(st.DB, r.ID)
	switch {
	case err != nil:
		return err
	case got.State == run.Completed:
		return nil
	case childErr != nil && got.State == run.Parked:
		return errs.Quiet(errs.Parked)
	case childErr != nil:
		return errs.Quiet(errs.Internal)
	}
	return errs.New(errs.Internal, "the %s of %s (run %s) didn't finish: it is %s; wisp workflow show %s",
		got.Workflow, got.Task, got.DisplayID, got.State, got.DisplayID)
}

const runUsage = "usage: wisp _run <run id> [--detached]"

// RunRunner is `wisp _run <run id> [--detached]`: it executes the run
// its qid names here, under the caller stored with it, never this
// process's. Only wisp starts it, once it has checked the run, so it
// refuses agents (workflow/run), as its environment alone says
// (envCaller): wisp starts it without an agent's variables (ResumeEnv),
// but under an agent's processes when the agent's command hands it off.
// --detached is handOff's: nobody watches its log, so a run that fails or
// parks also shows in tmux.
func RunRunner(args []string) error {
	if err := refuseAgent(envCaller(), "workflow", "run", policycheck.Facts{}); err != nil {
		return err
	}
	args, detached := takeFlag(args, "--detached")
	if len(args) != 1 {
		return errs.UsageText(runUsage)
	}
	id, err := qid.ParseOf[qid.Run](args[0])
	if err != nil {
		return errs.New(errs.Usage, "not a run id: %s", args[0])
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	r, err := run.Get(st.DB, id)
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	if r.Workflow == migrate.Name {
		// One migrate at a time (finding 32): a wisp migrate holds the
		// lock until it returns, so the run of its own task, detached,
		// waits for it, as does one wisp workflow resume finishes.
		lock, err := waitForMigrateLock()
		if err != nil {
			return err
		}
		defer lock.Close()
		if !detached {
			// wisp workflow resume, or a command finishing a run cut
			// short: wisp migrate's own checks first. A detached run's
			// wisp migrate checked it just before.
			if err := migrateRunReady(st, r); err != nil {
				return err
			}
		}
	}
	if detached {
		fmt.Printf("%s running %s of %s (run %s)\n", time.Now().Format(time.RFC3339), r.Workflow, r.Task, r.DisplayID)
	}
	// In the foreground, the scripts a run starts (remove's teardown) run
	// in wisp's process group, with the terminal's stdin, as the command
	// that started the run would run them; detached, in a group of their
	// own, with none.
	ctx := context.Background()
	if !detached {
		ctx = scripts.InForeground(ctx)
	}
	got, err := runForeground(ctx, e, r.ID)
	if err != nil && detached && (got.State == run.Failed || got.State == run.Parked) {
		_ = tmux.ShowMessageUntilKey("", couldntFinish(got, err)) // the log has the error too
	}
	switch {
	case err != nil:
	case got.Workflow == add.Name:
		// It links the task's skills again, and tells the agent that
		// started it, which may be running the command that finished it,
		// what its add made, as wispd does.
		addWorkflow(st, cfg).Completed(ctx, st, got, os.Stderr, os.Stdout)
	case got.Workflow == remove.Name:
		// It links the task's skills again when the task stays, as wispd
		// does.
		removeWorkflow(st, cfg).Completed(ctx, st, got, os.Stderr, os.Stdout)
	}
	return err
}

// migrateRunReady checks, before r, a migrate run, goes on, what wisp
// migrate checks before it resumes one (readySession): until its records
// move, an agent mid-turn or waiting on you in the task's running session
// refuses, with wisp migrate's message, and the run stays as it is; a
// session of the task's name with no tag is tagged with its id.
func migrateRunReady(st *sqlite.Store, r run.Run) error {
	p, err := migrate.ProgressOf(r)
	if err != nil || p.Moved {
		return err
	}
	id, err := task.ParseID(string(r.TaskID))
	if err != nil {
		return err
	}
	members, err := task.Members(st, id)
	if err != nil || len(members) == 0 {
		return err
	}
	_, err = readySession(st, members[0])
	return err
}

// waitForMigrateLock takes the migrate lock for a migrate run's _run or
// cancel, which move the task's folders. When a wisp migrate holds it,
// it says so, then waits for it.
func waitForMigrateLock() (*os.File, error) {
	lock, err := migrateLock(false)
	if errs.CodeOf(err) == errs.Conflict {
		fmt.Fprintln(os.Stderr, "wisp: waiting for wisp migrate")
		lock, err = migrateLock(true)
	}
	return lock, err
}

// couldntFinish is Decision 11's message for a detached run that failed
// or parked: "wisp: couldn't finish <workflow> of <task>: <err>; wisp
// workflow show <display id>".
func couldntFinish(r run.Run, err error) string {
	why := err.Error()
	var parked *run.ParkedError
	if errors.As(err, &parked) {
		why = fmt.Sprintf("parked at %s: %s", parked.Activity(), r.Reason)
	}
	return fmt.Sprintf("wisp: couldn't finish %s of %s: %s; wisp workflow show %s", r.Workflow, r.Task, why, r.DisplayID)
}
