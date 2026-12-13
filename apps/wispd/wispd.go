package wispd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"wisp/apps/wispd/internal/api"
	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/hooks"
	"wisp/apps/wispd/internal/instance"
	"wisp/apps/wispd/internal/server"
	"wisp/lib/client"
	"wisp/lib/client/spool"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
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
	defaultDrainEvery = 2 * time.Second
	defaultSweepAfter = time.Hour
	defaultLockWait   = 2 * time.Second
	// lockRetryEvery is how often Run tries a held lock again.
	lockRetryEvery = 50 * time.Millisecond
	// drainBatch is the most spooled events handed to Apply at once.
	drainBatch = 100
)

// Options are what Run needs.
type Options struct {
	Paths      client.Paths // the store is Paths.DB
	ConfigPath string       // config.toml; a missing file is the defaults
	Home       string       // what ~ means in config.toml
	Build      string
	UID, PID   int
	Exe        string        // the wisp executable, watched for changes; "" turns the watch off
	WatchEvery time.Duration // 10 s: the executable and the socket file
	DrainEvery time.Duration // 2 s
	SweepAfter time.Duration // 1 h: stale files in spool/tmp
	LockWait   time.Duration // 2 s: how long a held lock is tried again before ErrRunning
	// Consumers are the event consumers wispd runs. DispatchEvery is how
	// often the dispatcher passes when nothing wakes it (1 s); ManualChores
	// turns that timer off, so it passes only on a wake. DefaultOptions sets
	// ManualChores only in a test build run with WISP_TEST_CHORES=manual.
	Consumers     []consumer.Consumer
	DispatchEvery time.Duration
	ManualChores  bool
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
	// nil. Notify starts the waker that delivers the notes a hook's change
	// owes; DefaultOptions starts `wisp _notify`, and nil starts none.
	PaneInfo func(target string) (tmux.Pane, error)
	Notify   func()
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
		Build:      wire.ThisBuild(),
		UID:        os.Getuid(),
		PID:        os.Getpid(),
		Exe:        self(),
		WatchEvery: defaultWatchEvery,
		DrainEvery: defaultDrainEvery,
		SweepAfter: defaultSweepAfter,
		LockWait:   defaultLockWait,
		Now:        defaultNow(),
		Notify:     spawnNotify(self()),

		DispatchEvery:   consumer.Every,
		ManualChores:    manualChores(),
		FailedStartWait: failedStartWait(),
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

// spawnNotify starts a detached `wisp _notify` from exe, the waker: it
// delivers the notifications due by then. Best effort: the next change's
// waker delivers what this one misses.
func spawnNotify(exe string) func() {
	if exe == "" {
		return nil
	}
	return func() { _ = process.SpawnDetached([]string{exe, "_notify"}) }
}

// self is this executable's path with links resolved, as gateway/process.Self
// gives it, so installing a new wisp over it is seen. "" when it can't be found.
func self() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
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
// (migrating it) and read config.toml, place the event consumers, Listen,
// serve health, version and the reads (api.Register); drain and sweep the
// spool at start and every DrainEvery; run the consumers (a pass at start,
// every DispatchEvery and on each wake); watch Exe, the socket file and the
// store's file every WatchEvery. Returns nil when ctx ends, ErrRunning when
// the lock is still held after LockWait, ErrRestart when the executable,
// socket or store's file changed or a client asked it to restart (POST
// /v1/restart). A store that won't open, or a config.toml it can't read, is
// its error before it listens. It logs every error it returns, so its
// caller needn't.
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
	defer func() {
		if cerr := st.Close(); cerr != nil {
			cerr = fmt.Errorf("close the store: %w", cerr)
			if started { // as the lock's release: before that, the start failure carries it
				opts.Logf("%v", cerr)
			}
			err = errors.Join(err, cerr)
		}
	}()
	cfg, err := compose.LoadConfig(opts.ConfigPath, opts.Home, opts.Logf)
	if err != nil {
		return fmt.Errorf("read %s: %w", opts.ConfigPath, err)
	}

	sp, err := spool.Open(p.Spool)
	if err != nil {
		return err
	}
	// The consumers get their places before the first drain, so the
	// events it writes are handed to them rather than passed over as
	// history. A consumer that can't be placed now is placed by a pass.
	disp := consumer.NewDispatcher(st, opts.Consumers, opts.Now, opts.Logf)
	if err := disp.PlaceNew(); err != nil {
		opts.Logf("%v", err)
	}
	applier := hooks.Deps{
		Store:   st,
		Now:     opts.Now,
		Logf:    opts.Logf,
		Pane:    opts.PaneInfo,
		TagPane: tagPane,
		SetIcon: func(window, icon string) error { return tmux.SetWindowOption(window, "@ws_icon", icon) },
		Notify:  opts.Notify,
		Wake:    disp.Wake,
	}
	if opts.Apply == nil {
		opts.Apply = func(ctx context.Context, envs []wire.HookEnvelope) error { return hooks.ApplyAll(ctx, applier, envs) }
	}
	d := &daemon{opts: opts, st: st, cfg: cfg, spool: sp, disp: disp}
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
		Store:    st,
		Config:   func() compose.Config { return cfg },
		Composer: compose.Composer(st, cfg, opts.Logf),
		Now:      opts.Now,
		Alive:    opts.Alive,
		Session:  opts.Session,
		Version:  srv.Version(),
		Schema:   sqlite.Schema(),
		Procs:    snapshot.Procs,
		Panes:    tmux.ListPanes,
		TagPane:  tagPane,
		Logf:     opts.Logf,
		Wake:     disp.Wake,
		Failing:  disp.Failing,
		Hooks:    &applier,
	})
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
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
	dispatched := make(chan struct{}) // closed once the dispatcher stops
	go func() {
		disp.RunEvery(serveCtx, every)
		close(dispatched)
	}()
	started = true
	opts.Logf("wispd started: pid %d, build %s, socket %s", opts.PID, opts.Build, p.Socket)
	if opts.Ready != nil {
		opts.Ready()
	}

	why, err := d.loop(ctx, served, w, asked)
	stopServing()
	<-served
	<-dispatched // before the store closes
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

// tagPane tags a tmux pane with a pane id unless it has one, and gives
// the one it holds.
func tagPane(tmuxPane, id string) (string, error) {
	return tmux.ClaimPaneOption(tmuxPane, pane.Tag, id)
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

// daemon is a running wispd: its store, its config and its timers.
type daemon struct {
	opts  Options
	st    *sqlite.Store
	cfg   compose.Config
	spool *spool.Spool
	disp  *consumer.Dispatcher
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
		d.disp.Wake()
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
