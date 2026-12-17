package wispd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"wisp/apps/wispd/internal/api"
	"wisp/apps/wispd/internal/chores"
	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/hooks"
	"wisp/apps/wispd/internal/instance"
	"wisp/apps/wispd/internal/runner"
	"wisp/apps/wispd/internal/server"
	"wisp/apps/wispd/internal/taskwatch"
	"wisp/lib/client"
	"wisp/lib/client/spool"
	"wisp/lib/common/errs"
	"wisp/lib/common/proc"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-notification/desktop"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/notify"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	gwnotify "wisp/lib/gateway/notify"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

var (
	// ErrRunning means another wispd holds the lock.
	ErrRunning = instance.ErrRunning
	// ErrRestart means wispd stopped so launchd starts it again: its
	// executable or socket changed, or a client asked (POST /v1/restart).
	ErrRestart = errors.New("wispd stopped to restart")
)

const (
	defaultWatchEvery = 10 * time.Second
	// defaultWatchTaskEvery is the task watch's timer: while anyone
	// watches, the hub reads the tasks this often.
	defaultWatchTaskEvery = 2 * time.Second
	defaultDrainEvery     = 2 * time.Second
	defaultSweepAfter     = time.Hour
	defaultLockWait       = 2 * time.Second
	// defaultReleaseWait is how long a stopping wispd waits for its runs.
	defaultReleaseWait = 5 * time.Second
	// lockRetryEvery is how often Run tries a held lock again.
	lockRetryEvery = 50 * time.Millisecond
	// drainBatch is the most spooled events handed to Apply at once.
	drainBatch = 100
	// placeWait is how long Run tries again to place the event consumers
	// before it gives up starting.
	placeWait = 10 * time.Second
)

// Options are what Run needs.
type Options struct {
	Paths      client.Paths // the store is Paths.DB
	ConfigPath string       // config.toml; a missing file is the defaults
	Home       string       // what ~ means in config.toml
	// LegacyDir is the folder of the old JSON records (task.LegacyDir),
	// which wispd imports as it starts and wisp import asks it to; "" for
	// none.
	LegacyDir  string
	Build      string
	UID, PID   int
	Exe        string        // the wisp executable, watched for changes; "" turns the watch off
	WatchEvery time.Duration // 10 s: the executable and the socket file
	// WatchTaskEvery is the task watch's timer (DefaultOptions: 2 s):
	// while anyone watches GET /v1/watch, the hub reads the tasks this
	// often, for the changes
	// that poke it with nothing (a session killed with tmux, a branch, a
	// task turning dormant). 0 turns it off. DefaultOptions turns it off
	// with ManualChores, unless a test build's WISP_TEST_WATCH_TASK_EVERY
	// sets it.
	WatchTaskEvery time.Duration
	DrainEvery     time.Duration // 2 s
	SweepAfter     time.Duration // 1 h: stale files in spool/tmp
	LockWait       time.Duration // 2 s: how long a held lock is tried again before ErrRunning
	// Consumers are the event consumers wispd runs, besides the note
	// consumers (status/notify and desktop), which it runs when Notifier is
	// set. DispatchEvery is how often the dispatcher passes when nothing
	// wakes it (1 s). The rest are its chores' periods (Decision 38,
	// package chores): StatusEvery, the status chore's (5 s); NotifyEvery,
	// the notify chore's (250 ms); EventsEvery, the events chore's, which
	// prunes agent activity, the hook inbox and the ended tool calls (1 h);
	// PurgeEvery, the purge chore's (1 h); BackupEvery, the daily backup's
	// (1 h); HistoryEvery, the status history's (1 h); SweepEvery, the run
	// sweep's (1 h); ConfigEvery, how often config.toml is looked at
	// (2 s); and LogsEvery, wispd.log's rotation (a day). A chore whose
	// period is 0 has no timer and doesn't run at the start; a poke still
	// runs it (the purge after a remove, and the snapshots, which have no
	// timer). The notify chore runs only with a Notifier. ManualChores
	// turns every timer off, so the dispatcher passes only on a wake and a
	// chore runs only when poked or through a test route. DefaultOptions
	// sets ManualChores only in a test build run with
	// WISP_TEST_CHORES=manual.
	//
	// ManualResume leaves the runs a stopped process left as they are when
	// wispd starts (runner.ResumeUnfinished doesn't run), so a test's
	// interrupted runs stay interrupted; a start that meets one still
	// resumes it. DefaultOptions sets it only in a test build run with
	// WISP_TEST_RESUME=manual.
	Consumers     []consumer.Consumer
	Notifier      gwnotify.Notifier
	DispatchEvery time.Duration
	StatusEvery   time.Duration
	NotifyEvery   time.Duration
	EventsEvery   time.Duration
	PurgeEvery    time.Duration
	BackupEvery   time.Duration
	HistoryEvery  time.Duration
	SweepEvery    time.Duration
	ConfigEvery   time.Duration
	LogsEvery     time.Duration
	ManualChores  bool
	ManualResume  bool
	// StatusPass and NotifyPass are one pass of each chore, and Snapshot
	// one capture of the running sessions; nil is the chore itself
	// (package chores). Tests count them.
	StatusPass func(context.Context)
	NotifyPass func(context.Context)
	Snapshot   func()
	// FailedStartWait is how long Run waits, once it couldn't start and has
	// logged why, before it returns. launchd starts wispd again as soon as
	// it exits, so without the wait a damaged store or a bad config.toml
	// would be retried every second. 30 s from DefaultOptions; 0 doesn't wait.
	FailedStartWait time.Duration
	// Sleep waits d, or until ctx ends. nil is the real wait; tests record it.
	Sleep func(ctx context.Context, d time.Duration)
	// Apply takes drained hook events. nil applies them as POST
	// /v1/hooks/{harness} does, once each (hooks.ApplyAll); Run sets it.
	Apply func(context.Context, []wire.HookEnvelope) error
	// PaneInfo reads a pane of wispd's tmux server; tmux.PaneInfo when
	// nil.
	PaneInfo func(target string) (tmux.Pane, error)
	Now      func() time.Time
	// Alive reports whether a run's owner still runs; compose.OwnerAlive
	// when nil. Session is the tmux session a pane is in, "" for none;
	// compose.PaneSession when nil, which answers only for a pane of
	// wispd's own tmux server. The reads use both: a run whose owner is
	// gone reads as interrupted, and a caller outside every task is in its
	// pane's session's.
	Alive   func(run.Owner) (bool, error)
	Session func(tmuxSocket, tmuxPane string) string
	Logf    func(format string, args ...any)
	Ready   func() // tests: called once it serves
	// StartWithin is how long a command that starts a run may take to
	// check and plan it before wispd answers that it started nothing;
	// wire.StartWithin when 0.
	StartWithin time.Duration
	// Workflows are run besides wispd's own and a test build's
	// (test/steps); tests add theirs.
	Workflows []run.Workflow
	// ReleaseWait is how long wispd waits, once ctx has ended, for its runs
	// to stop after their current activity (5 s, under the 20 s of launchd's
	// default ExitTimeOut); the rest are left interrupted, for the next
	// wispd. On a restart it waits for each, serving meanwhile, until ctx
	// ends: then ReleaseWait more at most.
	ReleaseWait time.Duration
}

// DefaultOptions are what `wisp _daemon` runs with: the state folder's
// paths, ~/.config/wisp/config.toml, this build, this process, and this
// executable, watched.
func DefaultOptions() (Options, error) {
	paths, err := client.DefaultPaths()
	if err != nil {
		return Options{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Options{}, fmt.Errorf("find the home folder: %w", err)
	}
	return Options{
		Paths:      paths,
		ConfigPath: filepath.Join(home, ".config", "wisp", "config.toml"),
		Home:       home,
		LegacyDir:  task.LegacyDir(),
		Build:      wire.ThisBuild(),
		UID:        os.Getuid(),
		PID:        os.Getpid(),
		Exe:        process.Self(),
		WatchEvery: watchEvery(),
		DrainEvery: defaultDrainEvery,
		SweepAfter: defaultSweepAfter,
		LockWait:   defaultLockWait,
		Now:        defaultNow(),
		Notifier:   gwnotify.FromEnv(),

		DispatchEvery:   consumer.Every,
		StatusEvery:     chores.StatusEvery,
		NotifyEvery:     chores.NotifyEvery,
		EventsEvery:     chores.EventsEvery,
		PurgeEvery:      chores.PurgeEvery,
		BackupEvery:     chores.BackupEvery,
		HistoryEvery:    chores.HistoryEvery,
		SweepEvery:      chores.SweepEvery,
		ConfigEvery:     chores.ConfigEvery,
		LogsEvery:       chores.LogsEvery,
		ManualChores:    manualChores(),
		ManualResume:    manualResume(),
		FailedStartWait: failedStartWait(),
		WatchTaskEvery:  watchTaskEvery(manualChores()),
	}, nil
}

// WaitAfterFailedStart waits opts.FailedStartWait, or until ctx ends: what
// wispd does after it couldn't start, before it exits. wisp _daemon calls it
// too, for the failures before Run.
func WaitAfterFailedStart(ctx context.Context, opts Options) {
	if opts.FailedStartWait <= 0 {
		return
	}
	if opts.Sleep != nil {
		opts.Sleep(ctx, opts.FailedStartWait)
		return
	}
	t := time.NewTimer(opts.FailedStartWait)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (o Options) withDefaults() Options {
	if o.WatchEvery <= 0 {
		o.WatchEvery = defaultWatchEvery
	}
	if o.DrainEvery <= 0 {
		o.DrainEvery = defaultDrainEvery
	}
	if o.DispatchEvery <= 0 {
		o.DispatchEvery = consumer.Every
	}
	if o.SweepAfter <= 0 {
		o.SweepAfter = defaultSweepAfter
	}
	if o.LockWait <= 0 {
		o.LockWait = defaultLockWait
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Alive == nil {
		o.Alive = compose.OwnerAlive
	}
	if o.Session == nil {
		o.Session = compose.PaneSession
	}
	if o.PaneInfo == nil {
		o.PaneInfo = tmux.PaneInfo
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.ReleaseWait <= 0 {
		o.ReleaseWait = defaultReleaseWait
	}
	return o
}

// ownerOf names the uid that owns a folder. The tests replace it.
var ownerOf = func(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// releaseLock frees the lock when Run returns. The tests replace it.
var releaseLock = (*instance.Instance).Release

// Run: Paths.Check, the folder 0700 and the owner's, Acquire, open the store
// (migrating it) and read config.toml, place the event consumers, drain and
// sweep the spool (at start, then every DrainEvery), Listen, resume the runs
// a stopped process left (runner.ResumeUnfinished), serve health, version
// and the reads (api.Register); run the consumers (a pass at start, every
// DispatchEvery and on each wake); run the task watch's hub, which GET
// /v1/watch streams and each wake, each consumer pass that handled an
// event, each POST /v1/snapshot and each read of a changed config.toml
// pokes; watch Exe, the socket file and the store's file every
// WatchEvery. Returns nil when ctx ends, ErrRunning when the lock is still
// held after LockWait, ErrRestart when the executable, socket or store's
// file changed or a client asked it to restart (POST /v1/restart), once
// its runs are released and each watcher is told it stops. A store that
// won't open, or a config.toml it can't read, is its error before it
// listens. It logs every error it returns, so its caller needn't.
func Run(ctx context.Context, opts Options) (err error) {
	opts = opts.withDefaults()
	p := opts.Paths
	started := false
	// Deferred first, so it runs last: the lock is released and the store
	// closed by the time it waits.
	defer func() {
		if err != nil && !started && !errors.Is(err, ErrRunning) {
			opts.Logf("wispd couldn't start: %v", err)
			WaitAfterFailedStart(ctx, opts)
		}
	}()
	if err := p.Check(); err != nil {
		return err
	}
	if err := privateFolder(p.Dir, opts.UID); err != nil {
		return err
	}
	inst, err := acquire(ctx, p.Lock, opts.LockWait)
	if errors.Is(err, ErrRunning) {
		opts.Logf("another wispd holds the lock %s; leaving it to serve", p.Lock)
		return err
	}
	if err != nil {
		return err
	}
	defer func() {
		if relErr := releaseLock(inst); relErr != nil {
			if started { // the stop line is already logged; before that, the start failure carries it
				opts.Logf("%v", relErr)
			}
			err = errors.Join(err, relErr)
		}
	}()

	st, err := compose.Open(p.DB, opts.Logf)
	if err != nil {
		return err
	}
	// The close checkpoints the WAL into wisp.db, after the stop line: on a
	// busy disk it can take seconds, which launchd's default ExitTimeOut
	// (20 s) allows.
	defer func() {
		time.Sleep(storeCloseWait()) // a test build's stand-in for a slow close
		if cerr := st.Close(); cerr != nil {
			cerr = fmt.Errorf("close the store: %w", cerr)
			if started { // as the lock's release: before that, the start failure carries it
				opts.Logf("%v", cerr)
			}
			err = errors.Join(err, cerr)
		}
	}()
	seen := chores.ConfigStamp(opts.ConfigPath) // before the read: a change during it is read again
	cfg, err := compose.LoadConfig(opts.ConfigPath, opts.Home, opts.Logf)
	if err != nil {
		return fmt.Errorf("read %s: %w", opts.ConfigPath, err)
	}
	// What the chores, the reads and the composer use: cfg, then each
	// config.toml the config chore reads again that decodes (F12).
	shared := compose.NewShared(cfg)
	// One composer, for wispd's life, so its caches last: the reads and
	// the task watch share it. Then the config chore, and the task watch's
	// hub, which reads with both: they come before anything that wakes
	// (F11).
	composer := compose.Composer(st, shared, opts.Logf)
	reload := &chores.Reload{Path: opts.ConfigPath, Seen: seen, Shared: shared, Logf: opts.Logf,
		Read: func() (compose.Config, []string, error) { return compose.ReadConfig(opts.ConfigPath, opts.Home) }}
	hub := taskwatch.New(taskwatch.Options{
		Epoch: newEpoch(),
		Read:  readTasks(composer, opts.Now, reload.Error),
		Every: opts.WatchTaskEvery,
		Logf:  opts.Logf,
	})
	reload.Changed = hub.Poke
	// The old JSON records, before anything reads the tasks (7b-5 F25).
	compose.ImportLegacy(ctx, st, opts.LegacyDir, cfg.Worktree.OldRoot, opts.Logf)
	self, err := owner(opts.PID)
	if err != nil {
		return err
	}

	sp, err := spool.Open(p.Spool)
	if err != nil {
		return err
	}
	// The consumers get their places before the first drain, so the
	// events it writes are handed to them rather than passed over as
	// history. One that can't be placed is tried again; wispd doesn't
	// start without them all placed, so it loses no event (7b.16 M1).
	disp := consumer.NewDispatcher(st, slices.Concat(statusreport.SetupConsumers(st, setIcon, opts.Logf), opts.Consumers, noteConsumers(opts)), opts.Now, opts.Logf)
	if err := place(ctx, disp); err != nil {
		return err
	}
	// What wispd changes reaches the task watch: each wake after a commit,
	// and each pass in which a consumer handled an event.
	wake := func() { disp.Wake(); hub.Poke() }
	disp.AfterHandled(hub.Poke)
	applier := hooks.Deps{
		Store:   st,
		Now:     opts.Now,
		Logf:    opts.Logf,
		Pane:    opts.PaneInfo,
		TagPane: tagPane,
		SetIcon: setIcon,
		Wake:    wake,
	}
	if opts.Apply == nil {
		opts.Apply = func(ctx context.Context, envs []wire.HookEnvelope) error { return hooks.ApplyAll(ctx, applier, envs) }
	}
	d := &daemon{opts: opts, st: st, spool: sp, wake: wake}
	began := time.Now()
	d.drain(ctx)
	opts.Logf("the start drain took %s", time.Since(began).Round(time.Millisecond))

	ln, err := inst.Listen(p.Socket)
	if err != nil {
		return err
	}
	// Run removes the socket file itself, and only while it's still the one it made.
	ln.SetUnlinkOnClose(false)
	w, err := newWatch(opts.Exe, p.Socket, p.DB, opts.Logf)
	if err != nil {
		_ = ln.Close()
		if rmErr := os.Remove(p.Socket); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove the socket: %w", rmErr))
		}
		return err
	}

	// config.toml as it reads now, with its warnings: a request's, which
	// a command says, and a run's wispd resumes, which go to the log.
	readConfig := func() (compose.Config, []string, error) {
		cfg, warnings, err := compose.ReadConfig(opts.ConfigPath, opts.Home)
		if err != nil {
			return compose.Config{}, nil, errs.New(errs.Internal, "failed to load config: %w", err)
		}
		return cfg, warnings, nil
	}
	loadConfig := func() (compose.Config, error) {
		cfg, warnings, err := readConfig()
		for _, w := range warnings {
			opts.Logf("%s", w)
		}
		return cfg, err
	}
	// One status chore, whose Capturer takes the runs' snapshots too
	// (F18), whether or not a test's StatusPass stands in for its pass.
	chore := statusChore(opts, st, wake)
	capturer := chore.Capturer()
	// The watches of the agents the runs resumed end with wispd, before
	// the store closes: a restart forgets them.
	watches := compose.NewWatches(ctx)
	defer watches.Stop()
	// A poke before the chores start, as a run resumed below makes, is
	// kept for them.
	pokes := &pokes{early: map[string]bool{}}
	host := compose.Host{Exe: process.Self(), Logf: opts.Logf, Capturer: capturer,
		Watch: watches.Watcher(st, process.Self(), opts.Logf), Purge: func() { pokes.poke("purge") }}
	runs := runner.New(runner.Deps{
		Store: st,
		Workflows: func(cfg compose.Config) *run.Registry {
			return compose.Workflows(st, cfg, host, slices.Concat(opts.Workflows, testWorkflows())...)
		},
		Self:   self,
		Alive:  opts.Alive,
		Now:    opts.Now,
		Wake:   wake,
		Logf:   opts.Logf,
		Config: loadConfig,
	})
	// The runs a stopped process left go on before wispd serves, so a
	// command that meets one finds it running here: busy.
	if opts.ManualResume {
		opts.Logf("wispd: leaving the unfinished runs as they are (WISP_TEST_RESUME=manual)")
	} else if _, err := runs.ResumeUnfinished(ctx); err != nil {
		opts.Logf("wispd: resuming the unfinished runs: %v", err)
	}

	asked := make(chan string, 1) // why a client asked wispd to restart
	srv := server.New(server.Config{
		Build:   opts.Build,
		UID:     opts.UID,
		PID:     opts.PID,
		Started: opts.Now(),
		Exe:     opts.Exe,
		Logf:    opts.Logf,
		Restart: func(pid int) {
			select {
			case asked <- fmt.Sprintf("asked by pid %d", pid):
			default: // already asked
			}
		},
	})
	api.Register(srv, api.Deps{
		Store:       st,
		Config:      shared.Get,
		Composer:    composer,
		Now:         opts.Now,
		Alive:       opts.Alive,
		Session:     opts.Session,
		Version:     srv.Version(),
		Schema:      sqlite.Schema(),
		Procs:       func() ([]proc.Proc, error) { return process.Procs(context.Background()) },
		Panes:       tmux.ListPanes,
		TagPane:     tagPane,
		Logf:        opts.Logf,
		Wake:        wake,
		Failing:     disp.Failing,
		Hooks:       &applier,
		Exe:         process.Self(),
		Runner:      runs,
		LoadConfig:  readConfig,
		LegacyDir:   opts.LegacyDir,
		StartWithin: opts.StartWithin,
		Purge:       func() { pokes.poke("purge") },
		Snapshot:    func() { pokes.poke("snapshot"); hub.Poke() },
		ConfigError: reload.Error,
		Watch:       hub,
	})
	statusPass, notifyPass := passes(opts, st, wake, chore, capturer)
	// The snapshot chore's capture: its tmux and ps calls end with its
	// context.
	capture := func(ctx context.Context) {
		procs, _ := process.Procs(ctx) // none when ps fails
		capturer.CaptureContext(ctx, st, procs)
	}
	if opts.Snapshot != nil {
		capture = func(context.Context) { opts.Snapshot() }
	}
	registerTestRoutes(srv, disp, statusPass, notifyPass, capture,
		func(ctx context.Context) { _ = reload.Run(ctx) })
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	var background sync.WaitGroup // the hub, the dispatcher and the chores, stopped before the store closes
	// The hub runs before wispd serves; a watch's request context is a
	// child of its (F4).
	background.Go(func() { hub.Run(serveCtx) })
	var serveErr error
	served := make(chan struct{}) // closed once Serve returns serveErr
	go func() {
		serveErr = srv.Serve(serveCtx, ln)
		close(served)
	}()
	every := opts.DispatchEvery
	if opts.ManualChores {
		every = 0
	}
	background.Go(func() { disp.RunEvery(serveCtx, every) })
	sched := chores.Schedule(serveCtx, timed(opts, wispdChores(opts, st, shared, disp, statusPass, notifyPass, capture, reload)), opts.Now, opts.Logf)
	pokes.start(sched)
	background.Go(sched.Wait)
	started = true
	opts.Logf("wispd started: pid %d, build %s, socket %s", opts.PID, opts.Build, p.Socket)
	if opts.Ready != nil {
		opts.Ready()
	}

	why, err := d.loop(ctx, served, w, asked)
	if errors.Is(err, ErrRestart) {
		opts.Logf("wispd restarting: %s; releasing its runs first", why)
	}
	release(ctx, runs, opts)
	// Each watcher's stopping frame, once the runs released have reached
	// it, before the server stops (Decision 11). When ctx ended, the hub
	// has sent them itself, and this does nothing.
	hub.Stop(why)
	stopServing()
	<-served
	background.Wait() // before the store closes
	watches.Stop()
	switch {
	case err != nil:
	case serveErr != nil:
		err = fmt.Errorf("serve: %w", serveErr)
	case ctx.Err() == nil:
		err = errors.New("the server stopped on its own")
	}

	if w.ownsSocket() {
		if rmErr := os.Remove(p.Socket); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			opts.Logf("remove the socket %s: %v", p.Socket, rmErr)
		}
	}
	switch {
	case errors.Is(err, ErrRestart):
		opts.Logf("wispd stopped to restart: %s", why)
	case err != nil:
		opts.Logf("wispd stopped: %v", err)
	default:
		opts.Logf("wispd stopped: %s", why)
	}
	return err
}

// wispdChores are wispd's chores (Decision 38): the status chore's pass
// and the notify chore's (nil without a Notifier), the events chore,
// which only the consumers this wispd runs hold back (F24), the purge,
// the daily backup, the snapshots (capture), the status history, the run
// sweep, the config's reload and wispd.log's rotation.
func wispdChores(opts Options, st *sqlite.Store, shared *compose.Shared, disp *consumer.Dispatcher,
	status, notes func(context.Context), capture func(context.Context), reload *chores.Reload) []chores.Chore {
	pass := func(name string, every time.Duration, pass func(context.Context)) chores.Chore {
		return chores.Chore{Name: name, Every: every, AtStart: true, Run: func(ctx context.Context) error { pass(ctx); return nil }}
	}
	cs := []chores.Chore{pass("status", chores.StatusEvery, status)}
	if notes != nil {
		cs = append(cs, pass("notify", chores.NotifyEvery, notes))
	}
	purge := &chores.Purge{
		Dirs: func() []string {
			cfg := shared.Get()
			return trash.Dirs(cfg.Task.TasksDir, cfg.Worktree.OldRoot)
		},
		Command: func() []string { return trash.PurgeCommand(process.Self(), process.LookPath) },
		Start:   process.RunChild,
	}
	return append(cs,
		(&chores.Events{Store: st, Now: opts.Now, Logf: opts.Logf, Consumers: disp.Names()}).Chore(),
		purge.Chore(),
		(&chores.Backup{Store: st, Now: opts.Now, Logf: opts.Logf}).Chore(),
		chores.Snapshot(capture),
		(&chores.History{Store: st, Now: opts.Now}).Chore(),
		(&chores.Sweep{Store: st, Now: opts.Now, Logf: opts.Logf}).Chore(),
		reload.Chore(),
		(&chores.Logs{Path: opts.Paths.Log, Logf: opts.Logf}).Chore(),
	)
}

// timed gives each chore its period from opts (its name's Options field;
// the snapshots have none): one whose period is 0 gets no timer and
// doesn't run at the start, and with ManualChores none does. A poke
// still runs it.
func timed(opts Options, cs []chores.Chore) []chores.Chore {
	every := map[string]time.Duration{
		"status": opts.StatusEvery, "notify": opts.NotifyEvery, "events": opts.EventsEvery,
		"purge": opts.PurgeEvery, "backup": opts.BackupEvery, "history": opts.HistoryEvery,
		"sweep": opts.SweepEvery, "config": opts.ConfigEvery, "logs": opts.LogsEvery,
	}
	out := make([]chores.Chore, len(cs))
	for i, c := range cs {
		c.Every = every[c.Name]
		if c.Every <= 0 || opts.ManualChores {
			c.Every, c.AtStart = 0, false
		}
		out[i] = c
	}
	return out
}

// pokes hands a poke to the chores once they run (start); one asked for
// before is kept until then.
type pokes struct {
	mu    sync.Mutex
	sched *chores.Scheduler
	early map[string]bool
}

func (p *pokes) poke(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sched == nil {
		p.early[name] = true
		return
	}
	p.sched.Poke(name)
}

func (p *pokes) start(s *chores.Scheduler) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sched = s
	for name := range p.early {
		s.Poke(name)
	}
}

// place places disp's consumers, trying again every lockRetryEvery until
// placeWait passes or ctx ends.
func place(ctx context.Context, disp *consumer.Dispatcher) error {
	deadline := time.Now().Add(placeWait)
	for {
		err := disp.PlaceNew()
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(lockRetryEvery):
		}
	}
}

// noteConsumers are the consumers that turn a status change into a desktop
// notification, when opts has a Notifier: status/notify schedules the note
// a change owes, and desktop posts each notification.requested.
func noteConsumers(opts Options) []consumer.Consumer {
	if opts.Notifier == nil {
		return nil
	}
	return []consumer.Consumer{
		notify.Consumer(),
		desktop.New(opts.Notifier).Consumer(opts.Now, notify.Late, opts.Logf),
	}
}

// statusChore is wispd's status chore over st, reading and tagging panes
// in its tmux server, and waking with wake: the runs take their
// snapshots with its Capturer.
func statusChore(opts Options, st *sqlite.Store, wake func()) *chores.Status {
	return &chores.Status{
		Store: st, Now: opts.Now, Logf: opts.Logf,
		ListPanes: tmux.ListPanesContext, ReadPane: opts.PaneInfo,
		SetPaneTag: func(ctx context.Context, tmuxPane, id string) error {
			return tmux.SetPaneOptionContext(ctx, tmuxPane, pane.Tag, id)
		},
		ClaimPaneTag: tagPaneContext,
		SetIcon:      setIconContext,
		Focused:      tmux.FocusedSessionsContext,
		ListAgents:   chores.ClaudeAgents,
		Procs:        process.Procs,
		StartTimes:   process.StartTimesOf,
		ProjectsDir:  chores.ClaudeProjectsDir(),
		Wake:         wake,
	}
}

// passes are one pass of the status chore and of the notify chore: opts'
// StatusPass and NotifyPass, or the chores themselves, the status chore
// being chore, capturing with capturer, the runs' Capturer too. The
// notify chore is nil without a Notifier. The notify chore wakes with
// wake.
func passes(opts Options, st *sqlite.Store, wake func(), chore *chores.Status, capturer snapshot.Capturer) (status, notes func(context.Context)) {
	status, notes = opts.StatusPass, opts.NotifyPass
	if status == nil {
		chore.Capture = capturer.CaptureContext
		status = chore.Pass
	}
	if notes == nil && opts.Notifier != nil {
		read := opts.PaneInfo
		c := &chores.Notify{
			Store: st, Now: opts.Now, Logf: opts.Logf, Wake: wake,
			Look: func(tmuxPane string) (string, bool, error) {
				p, err := read(tmuxPane)
				return p.Session, p.Looking, err
			},
		}
		notes = c.Pass
	}
	return status, notes
}

// setIcon sets a window's @ws_icon.
func setIcon(window, icon string) error { return setIconContext(context.Background(), window, icon) }

// setIconContext is setIcon, killing tmux once ctx ends.
func setIconContext(ctx context.Context, window, icon string) error {
	return tmux.SetWindowOptionContext(ctx, window, "@ws_icon", icon)
}

// tagPane tags a tmux pane with a pane id unless it has one, and gives
// the one it holds.
func tagPane(tmuxPane, id string) (string, error) {
	return tagPaneContext(context.Background(), tmuxPane, id)
}

// tagPaneContext is tagPane, killing tmux once ctx ends.
func tagPaneContext(ctx context.Context, tmuxPane, id string) (string, error) {
	return tmux.ClaimPaneOptionContext(ctx, tmuxPane, pane.Tag, id)
}

// acquire takes the lock, trying again until wait passes: a daemon launchd
// has just booted out can hold it while it stops. It never touches the socket.
func acquire(ctx context.Context, lock string, wait time.Duration) (*instance.Instance, error) {
	deadline := time.Now().Add(wait)
	for {
		inst, err := instance.Acquire(lock)
		if !errors.Is(err, ErrRunning) || !time.Now().Before(deadline) {
			return inst, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(lockRetryEvery):
		}
	}
}

// privateFolder makes the state folder, mode 0700, and refuses one another user owns.
func privateFolder(dir string, uid int) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make wispd's folder: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("check wispd's folder: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("wispd's folder %s is not a folder", dir)
	}
	if owner, ok := ownerOf(fi); !ok || int(owner) != uid {
		return fmt.Errorf("wispd's folder %s is owned by another user", dir)
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("make wispd's folder private: %w", err)
		}
	}
	return nil
}

// ExitCode is the process's exit code for Run's error: 0 for nil and
// ErrRunning (so launchd's KeepAlive doesn't loop), wire.ExitRestart (75)
// for ErrRestart, and 1 for anything else.
func ExitCode(err error) int {
	switch {
	case err == nil, errors.Is(err, ErrRunning):
		return 0
	case errors.Is(err, ErrRestart):
		return wire.ExitRestart
	default:
		return 1
	}
}

// daemon is a running wispd: its store, its spool, and its wake, which
// asks the dispatcher for a pass and pokes the task watch.
type daemon struct {
	opts  Options
	st    *sqlite.Store
	spool *spool.Spool
	wake  func()
	// failing is each step's last error logged, so a lasting one is logged
	// once. A step's entry goes when the step next succeeds.
	failing map[string]string
}

// loop drains and watches until ctx ends, the watch sees a change, a client
// asks for a restart, or the server stops. It returns why it stopped, and
// ErrRestart for a change or a client's asking.
func (d *daemon) loop(ctx context.Context, served <-chan struct{}, w *watch, asked <-chan string) (string, error) {
	drainT := time.NewTicker(d.opts.DrainEvery)
	defer drainT.Stop()
	watchT := time.NewTicker(d.opts.WatchEvery)
	defer watchT.Stop()
	for {
		select {
		case <-ctx.Done():
			return "asked to stop", nil
		case <-served:
			if ctx.Err() != nil {
				return "asked to stop", nil
			}
			return "its server stopped", nil // Run reports the server's error
		case <-drainT.C:
			d.drain(ctx)
		case <-watchT.C:
			if why := w.changed(); why != "" {
				return why, ErrRestart
			}
		case why := <-asked:
			return why, ErrRestart
		}
	}
}

// drain hands spooled events to Apply, then sweeps tmp/.
func (d *daemon) drain(ctx context.Context) {
	logf := d.opts.Logf
	n, err := d.spool.Drain(ctx, drainBatch, d.opts.Apply)
	if n > 0 {
		logf("applied %d spooled hook events", n)
		d.wake()
	}
	if ctx.Err() == nil {
		d.result("drain the spool", err)
	}
	n, err = d.spool.Sweep(d.opts.Now(), d.opts.SweepAfter)
	if n > 0 {
		logf("swept %d stale files from the spool's tmp/", n)
	}
	d.result("sweep the spool", err)
}

// result logs a step's error unless it is the one the step last logged.
// A success clears the step, so the same error returning is logged again.
func (d *daemon) result(step string, err error) {
	if err == nil {
		delete(d.failing, step)
		return
	}
	msg := err.Error()
	if d.failing[step] == msg {
		return
	}
	if d.failing == nil {
		d.failing = map[string]string{}
	}
	d.failing[step] = msg
	d.opts.Logf("%s: %s", step, msg)
}

// owner is wispd as its runs' owner: pid and its start time. A run is
// claimed only with both, so another process can tell when wispd has
// stopped.
func owner(pid int) (run.Owner, error) {
	started, err := process.Started(pid)
	if err != nil {
		return run.Owner{}, fmt.Errorf("read wispd's start time: %w", err)
	}
	if started == "" {
		return run.Owner{}, fmt.Errorf("ps gave no start time for wispd (pid %d)", pid)
	}
	return run.Owner{PID: pid, Started: started}, nil
}

// release stops wispd's runs after their current activities, serving
// meanwhile, and starting none. On a restart (ctx still on) it waits for
// each; once ctx ends, before or during the wait, for opts.ReleaseWait at
// most: a run still in its activity then is left for the next wispd.
func release(ctx context.Context, runs *runner.Runner, opts Options) {
	wait, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The timer may fire after release returns: cancelling again is a no-op.
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(opts.ReleaseWait, cancel) })
	defer stop()
	runs.ReleaseAll(wait)
}

// readTasks is the task watch's read: every task's row as GET /v1/tasks
// gives it (the composer's Gather, Assemble at now, api.TaskOf), and the
// config's error.
func readTasks(c *view.Composer, now func() time.Time, configError func() string) func(context.Context) (taskwatch.State, error) {
	return func(ctx context.Context) (taskwatch.State, error) {
		f, err := c.Gather(ctx)
		if err != nil {
			return taskwatch.State{}, err
		}
		items := view.Assemble(f, now())
		st := taskwatch.State{Tasks: make([]wire.Task, 0, len(items)), Config: configError()}
		for _, it := range items {
			st.Tasks = append(st.Tasks, api.TaskOf(it))
		}
		return st, nil
	}
}
