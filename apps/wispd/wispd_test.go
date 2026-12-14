package wispd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/apps/wispd/internal/instance"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/client/spool"
	"wisp/lib/common/actor"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/lock"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/sqlite/sqlitetest"
	"wisp/lib/wire"
)

const (
	tick = 20 * time.Millisecond
	wait = 2 * time.Second
)

// logs collects a daemon's log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func options(t *testing.T, p client.Paths) Options {
	t.Helper()
	l := &logs{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("wispd's log:\n%s", l)
		}
	})
	home := t.TempDir()
	return Options{
		Paths:      p,
		ConfigPath: filepath.Join(home, ".config", "wisp", "config.toml"),
		Home:       home,
		Build:      "b-test",
		UID:        os.Getuid(),
		PID:        os.Getpid(),
		WatchEvery: tick,
		DrainEvery: tick,
		LockWait:   tick,
		Logf:       l.logf,
	}
}

// running is a Run in the background.
type running struct {
	cancel context.CancelFunc
	done   chan error
}

// start runs opts until the test ends, and returns once it serves.
func start(t *testing.T, opts Options) *running {
	t.Helper()
	ready := make(chan struct{})
	prev := opts.Ready
	opts.Ready = func() {
		if prev != nil {
			prev()
		}
		close(ready)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-r.done:
			_ = err // a test that cares checks it with result
		case <-time.After(wait):
			t.Error("Run didn't return after the test ended")
		}
	})
	select {
	case <-ready:
	case err := <-r.done:
		r.done <- err
		t.Fatalf("Run returned before it served: %v", err)
	case <-time.After(wait):
		t.Fatal("Run didn't serve within 2 s")
	}
	return r
}

// result waits for Run to return.
func (r *running) result(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err // for the cleanup
		return err
	case <-time.After(wait):
		t.Fatal("Run didn't return within 2 s")
		return nil
	}
}

func healthy(t *testing.T, socket string) bool {
	t.Helper()
	return client.New(socket).Up(context.Background(), client.CommandBudget)
}

func TestRunServesUntilItsContextEnds(t *testing.T) {
	p := clienttest.Paths(t)
	r := start(t, options(t, p))
	if !healthy(t, p.Socket) {
		t.Fatal("health didn't answer once Run served")
	}
	r.cancel()
	if err := r.result(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket file is still there: %v", err)
	}
	i, err := instance.Acquire(p.Lock)
	if err != nil {
		t.Fatalf("the lock is still held: %v", err)
	}
	_ = i.Release()
}

func TestASecondRunIsErrRunningAndTheFirstKeepsServing(t *testing.T) {
	p := clienttest.Paths(t)
	start(t, options(t, p))
	before, err := os.Lstat(p.Socket)
	if err != nil {
		t.Fatal(err)
	}

	err = Run(context.Background(), options(t, p))
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("second Run = %v, want ErrRunning", err)
	}
	after, err := os.Lstat(p.Socket)
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("the second Run touched the socket file: %v", err)
	}
	if !healthy(t, p.Socket) {
		t.Error("the first stopped answering health")
	}
}

// After launchd boots a daemon out, the one it starts next can find the old
// one still holding the lock while it stops. Run waits LockWait for it.
func TestRunTakesALockReleasedWithinLockWait(t *testing.T) {
	p := clienttest.Paths(t)
	old, err := instance.Acquire(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)
		released <- old.Release()
	}()

	opts := options(t, p)
	opts.LockWait = wait
	start(t, opts)
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if !healthy(t, p.Socket) {
		t.Fatal("health didn't answer once Run took the lock")
	}
}

func TestRunAfterACrashServesOnTheStaleSocket(t *testing.T) {
	p := clienttest.Paths(t)
	if err := os.Chmod(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()

	start(t, options(t, p))
	if !healthy(t, p.Socket) {
		t.Fatal("health didn't answer on the stale socket's path")
	}
}

func TestRunRefusesAStateFolderAnotherUserOwns(t *testing.T) {
	old := ownerOf
	t.Cleanup(func() { ownerOf = old })
	ownerOf = func(os.FileInfo) (uint32, bool) { return uint32(os.Getuid()) + 1, true }

	p := clienttest.Paths(t)
	err := Run(context.Background(), options(t, p))
	if err == nil || errors.Is(err, ErrRunning) {
		t.Fatalf("Run = %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), p.Dir) {
		t.Errorf("error %q doesn't name %s", err, p.Dir)
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run made a socket: %v", err)
	}
}

func envelope(t *testing.T) wire.HookEnvelope {
	t.Helper()
	e, err := wire.NewEnvelope("claude", "Stop", []byte(`{"n":1}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func openSpool(t *testing.T, p client.Paths) *spool.Spool {
	t.Helper()
	s, err := spool.Open(p.Spool)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// applied records the envelope ids an applier was handed.
type applied struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (a *applied) apply(_ context.Context, envs []wire.HookEnvelope) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range envs {
		a.ids[e.ID] = true
	}
	return nil
}

func (a *applied) has(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ids[id]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("after 2 s, %s", what)
		}
		time.Sleep(tick / 4)
	}
}

func TestRunDrainsTheSpoolAtStartAndOnItsTimer(t *testing.T) {
	p := clienttest.Paths(t)
	s := openSpool(t, p)
	early := []wire.HookEnvelope{envelope(t), envelope(t)}
	for _, e := range early {
		if err := s.Put(e); err != nil {
			t.Fatal(err)
		}
	}

	a := &applied{ids: map[string]bool{}}
	opts := options(t, p)
	opts.Apply = a.apply
	var atReady []bool
	opts.Ready = func() {
		for _, e := range early {
			atReady = append(atReady, a.has(e.ID))
		}
	}
	start(t, opts)
	for i, ok := range atReady {
		if !ok {
			t.Errorf("envelope %d, spooled before Run, wasn't applied before it served", i)
		}
	}

	late := envelope(t)
	if err := s.Put(late); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an envelope spooled while Run serves wasn't applied", func() bool { return a.has(late.ID) })
	eventually(t, "new/ still holds applied envelopes", func() bool {
		c, err := s.Count()
		return err == nil && c.New == 0
	})
}

func TestRunWithoutAnApplierAppliesTheSpoolItself(t *testing.T) {
	p := clienttest.Paths(t)
	s := openSpool(t, p)
	// A hook from no pane: wispd's own applier changes nothing for it,
	// and it leaves new/.
	if err := s.Put(envelope(t)); err != nil {
		t.Fatal(err)
	}
	// A hook killed mid-write leaves its file in tmp/.
	stale := filepath.Join(p.Spool, "tmp", envelope(t).ID+".json")
	if err := os.WriteFile(stale, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	opts := options(t, p)
	opts.Apply = nil
	start(t, opts)
	eventually(t, "the stale tmp/ file wasn't swept", func() bool {
		_, err := os.Lstat(stale)
		return errors.Is(err, os.ErrNotExist)
	})
	eventually(t, "new/ wasn't drained", func() bool {
		left, err := os.ReadDir(filepath.Join(p.Spool, "new"))
		return err == nil && len(left) == 0
	})
}

func TestRunRestartsWhenItsExecutableChanges(t *testing.T) {
	p := clienttest.Paths(t)
	exe := filepath.Join(t.TempDir(), "wisp")
	if err := os.WriteFile(exe, []byte("build 1"), 0o700); err != nil {
		t.Fatal(err)
	}
	opts := options(t, p)
	opts.Exe = exe
	r := start(t, opts)
	time.Sleep(2 * tick) // a few ticks with nothing changed

	if err := os.WriteFile(exe, []byte("build 2, longer"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket file is still there: %v", err)
	}
}

func TestRunRestartsWhenItsSocketIsRemoved(t *testing.T) {
	p := clienttest.Paths(t)
	r := start(t, options(t, p))
	time.Sleep(2 * tick)
	if err := os.Remove(p.Socket); err != nil {
		t.Fatal(err)
	}
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
}

// A socket file put in place of the daemon's is someone else's: the daemon
// restarts and leaves it.
func TestRunRestartsWhenItsSocketIsReplacedAndLeavesTheNewOne(t *testing.T) {
	p := clienttest.Paths(t)
	r := start(t, options(t, p))
	if err := os.Remove(p.Socket); err != nil {
		t.Fatal(err)
	}
	other, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
	if _, err := os.Lstat(p.Socket); err != nil {
		t.Errorf("Run removed a socket it didn't make: %v", err)
	}
}

func TestRestartMakesRunReturnErrRestart(t *testing.T) {
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	r := start(t, opts)
	if err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatalf("POST %s: %v", wire.PathRestart, err)
	}
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
	if want := fmt.Sprintf("wispd stopped to restart: asked by pid %d", os.Getpid()); l.count(want) != 1 {
		t.Errorf("the log lacks %q:\n%s", want, l)
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket file is still there: %v", err)
	}
}

func TestExitCode(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{nil, 0},
		{ErrRunning, 0},
		{fmt.Errorf("start: %w", ErrRunning), 0},
		{ErrRestart, wire.ExitRestart},
		{errors.New("disk full"), 1},
	} {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("ExitCode(%v) = %d, want %d", c.err, got, c.want)
		}
	}
	if wire.ExitRestart != 75 {
		t.Errorf("wire.ExitRestart = %d, want 75", wire.ExitRestart)
	}
}

func TestDefaultOptionsUseTheStateFolderAndThisBuild(t *testing.T) {
	state := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("WISP_STATE_DIR", "")
	opts, err := DefaultOptions()
	if err != nil {
		t.Fatal(err)
	}
	if want := client.PathsIn(filepath.Join(state, "wisp")); opts.Paths != want {
		t.Errorf("Paths = %+v, want %+v", opts.Paths, want)
	}
	if want := filepath.Join(os.Getenv("HOME"), ".config", "wisp", "config.toml"); opts.ConfigPath != want || opts.Home != os.Getenv("HOME") {
		t.Errorf("ConfigPath, Home = %q, %q; want %q, %q", opts.ConfigPath, opts.Home, want, os.Getenv("HOME"))
	}
	if opts.Build != wire.ThisBuild() || opts.UID != os.Getuid() || opts.PID != os.Getpid() {
		t.Errorf("Build, UID, PID = %q, %d, %d", opts.Build, opts.UID, opts.PID)
	}
	if opts.Exe == "" || !filepath.IsAbs(opts.Exe) {
		t.Errorf("Exe = %q, want this executable's absolute path", opts.Exe)
	}
	if opts.WatchEvery != 10*time.Second || opts.DrainEvery != 2*time.Second || opts.SweepAfter != time.Hour || opts.LockWait != 2*time.Second {
		t.Errorf("WatchEvery, DrainEvery, SweepAfter, LockWait = %v, %v, %v, %v", opts.WatchEvery, opts.DrainEvery, opts.SweepAfter, opts.LockWait)
	}
	if opts.FailedStartWait != 30*time.Second {
		t.Errorf("FailedStartWait = %v, want 30s", opts.FailedStartWait)
	}
	if want := filepath.Join(os.Getenv("HOME"), ".config", "wisp", "workspaces"); opts.LegacyDir != want {
		t.Errorf("LegacyDir = %q, want %q", opts.LegacyDir, want)
	}
}

// count is how many logged lines contain s.
func (l *logs) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, s) {
			n++
		}
	}
	return n
}

// A lasting error is logged once per step, even while two steps fail
// together, and again when it returns after the step succeeded.
func TestALastingSpoolErrorIsLoggedOnceForEachStep(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads a folder at mode 0")
	}
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	d := &daemon{opts: opts.withDefaults(), spool: openSpool(t, p)}
	newDir, tmpDir := filepath.Join(p.Spool, "new"), filepath.Join(p.Spool, "tmp")
	lock := func(mode os.FileMode) {
		t.Helper()
		for _, dir := range []string{newDir, tmpDir} {
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { lock(0o700) })
	ctx := context.Background()

	lock(0)
	for range 5 {
		d.drain(ctx)
	}
	if c, s := l.count("drain the spool"), l.count("sweep the spool"); c != 1 || s != 1 {
		t.Fatalf("after 5 ticks with both failing, logged drain %d and sweep %d times, want 1 each:\n%s", c, s, l)
	}

	lock(0o700)
	d.drain(ctx)
	lock(0)
	for range 3 {
		d.drain(ctx)
	}
	if c, s := l.count("drain the spool"), l.count("sweep the spool"); c != 2 || s != 2 {
		t.Errorf("after a success and the same errors again, logged drain %d and sweep %d times, want 2 each:\n%s", c, s, l)
	}
}

// Run logs an error that stops it starting, once: wisp _daemon adds no line of its own.
func TestRunLogsAFailureToStartOnce(t *testing.T) {
	p := clienttest.Paths(t)
	if err := os.Chmod(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Socket, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	if err := Run(context.Background(), opts); err == nil {
		t.Fatal("Run served over a regular file")
	}
	if n := l.count("is not a socket"); n != 1 {
		t.Errorf("the failure was logged %d times, want 1:\n%s", n, l)
	}
}

// A lock that won't release after serving is logged once, after the stop line.
func TestRunLogsAFailedReleaseOnce(t *testing.T) {
	old := releaseLock
	t.Cleanup(func() { releaseLock = old })
	releaseLock = func(i *instance.Instance) error {
		_ = old(i)
		return errors.New("release wispd's lock: bad file descriptor")
	}

	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	r := start(t, opts)
	r.cancel()
	err := r.result(t)
	if err == nil || !strings.Contains(err.Error(), "bad file descriptor") {
		t.Fatalf("Run = %v, want the release error", err)
	}
	if n := l.count("bad file descriptor"); n != 1 {
		t.Errorf("the release error was logged %d times, want 1:\n%s", n, l)
	}
	if n := l.count("wispd stopped"); n != 1 {
		t.Errorf("the stop line was logged %d times, want 1:\n%s", n, l)
	}
}

// at19 makes p's wisp.db a database at migration 19.
func at19(t *testing.T, p client.Paths) {
	t.Helper()
	sqlitetest.At19(t, p.DB)
}

// schemaOf is the newest migration p's wisp.db records, read without
// opening it as a store.
func schemaOf(t *testing.T, p client.Paths) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+p.DB+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT MAX(id) FROM migration").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// wispd migrates the store before it listens, keeping the database as it
// was in backups/.
func TestRunMigratesBeforeItServes(t *testing.T) {
	p := clienttest.Paths(t)
	at19(t, p)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.Ready = func() {
		if n := schemaOf(t, p); n != sqlite.Schema() {
			t.Errorf("serving with wisp.db at %d, want %d", n, sqlite.Schema())
		}
	}
	start(t, opts)
	if _, err := os.Stat(filepath.Join(p.Dir, "backups", fmt.Sprintf("wisp-before-%d.db", sqlite.Schema()))); err != nil {
		t.Errorf("no backup before migrating: %v", err)
	}
	if want := fmt.Sprintf("wispd: migrating wisp.db to %d", sqlite.Schema()); l.count(want) != 1 {
		t.Errorf("the log lacks %q:\n%s", want, l)
	}
}

// A store that won't open is Run's error, before it listens: launchd starts
// it again after its throttle.
func TestRunWithADamagedStoreFails(t *testing.T) {
	p := clienttest.Paths(t)
	if err := os.WriteFile(p.DB, []byte("not a database, but long enough to look like a header to sqlite......."), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.Ready = func() { t.Error("Run served with a damaged store") }
	err := Run(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "is damaged or is not a SQLite database") {
		t.Fatalf("Run = %v, want the damaged-database error", err)
	}
	if ExitCode(err) != 1 {
		t.Errorf("ExitCode = %d, want 1", ExitCode(err))
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run listened: %v", err)
	}
	if n := l.count("is damaged or is not a SQLite database"); n != 1 {
		t.Errorf("the error was logged %d times, want 1:\n%s", n, l)
	}
}

// A missing wisp.db beside backups isn't a first start: someone moved it
// aside (the damaged-database steps), and wisp db restore puts a backup
// back. wispd doesn't make an empty database in its place, which hooks
// would write into; it logs why it can't start, as for any other reason.
func TestRunWontMakeANewStoreBesideBackups(t *testing.T) {
	p := clienttest.Paths(t)
	backup, err := sqlite.Open(filepath.Join(sqlite.BackupDir(p.DB), "wisp-2026-12-01.db"))
	if err != nil {
		t.Fatal(err)
	}
	backup.Close()
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	opts.Ready = func() { t.Error("Run served with no store"); stop() }
	err = Run(ctx, opts)
	if err == nil || !strings.Contains(err.Error(), "wisp db restore") {
		t.Fatalf("Run = %v, want an error naming wisp db restore", err)
	}
	if ExitCode(err) != 1 {
		t.Errorf("ExitCode = %d, want 1", ExitCode(err))
	}
	if _, err := os.Lstat(p.DB); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run made wisp.db: %v", err)
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run listened: %v", err)
	}
	if n := l.count("wispd couldn't start: " + err.Error()); n != 1 {
		t.Errorf("the reason was logged %d times, want 1:\n%s", n, l)
	}
}

// A config.toml wispd can't read stops it starting, as it stops a command.
func TestRunWithABadConfigFails(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	if err := os.MkdirAll(filepath.Dir(opts.ConfigPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.ConfigPath, []byte("tasks_dir = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts.Ready = func() { t.Error("Run served with a config it can't read") }
	if err := Run(context.Background(), opts); err == nil {
		t.Fatal("Run = nil, want the config's error")
	}
	if _, err := os.Lstat(p.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Run listened: %v", err)
	}
}

// wisp db restore puts another file in wisp.db's place: wispd restarts to
// open it.
func TestRunRestartsWhenItsDatabaseIsReplaced(t *testing.T) {
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	r := start(t, opts)
	time.Sleep(2 * tick) // a few ticks with nothing changed

	other := filepath.Join(p.Dir, "restored.db")
	st, err := sqlite.Open(other)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.Rename(other, p.DB); err != nil {
		t.Fatal(err)
	}
	if err := r.result(t); !errors.Is(err, ErrRestart) {
		t.Fatalf("Run = %v, want ErrRestart", err)
	}
	if want := "wispd stopped to restart: " + p.DB + " was replaced"; l.count(want) != 1 {
		t.Errorf("the log lacks %q:\n%s", want, l)
	}
}

// sleeps records each wait asked of Options.Sleep, without waiting.
type sleeps struct {
	mu  sync.Mutex
	got []time.Duration
	at  func() // runs at each wait
}

func (s *sleeps) sleep(_ context.Context, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, d)
	if s.at != nil {
		s.at()
	}
}

// A wispd that can't start waits FailedStartWait before it returns, so
// launchd, which restarts it as soon as it exits, doesn't retry a store or
// config the owner must fix every second. It has logged why and released
// the lock by then.
func TestRunWaitsAfterAFailedStart(t *testing.T) {
	p := clienttest.Paths(t)
	if err := os.WriteFile(p.DB, []byte("not a database, but long enough to look like a header to sqlite......."), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &logs{}
	s := &sleeps{}
	s.at = func() {
		if n := l.count("wispd couldn't start"); n != 1 {
			t.Errorf("at the wait, the failure was logged %d times, want 1:\n%s", n, l)
		}
		inst, err := acquire(context.Background(), p.Lock, 0)
		if err != nil {
			t.Errorf("at the wait, the lock is still held: %v", err)
			return
		}
		_ = releaseLock(inst)
	}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.FailedStartWait = 30 * time.Second
	opts.Sleep = s.sleep
	if err := Run(context.Background(), opts); ExitCode(err) != 1 {
		t.Fatalf("Run = %v, want an error that exits 1", err)
	}
	if !slices.Equal(s.got, []time.Duration{30 * time.Second}) {
		t.Errorf("waits = %v, want one of 30s", s.got)
	}
}

// Only a failed start waits: one that served, or found another wispd
// serving, returns at once.
func TestRunWaitsOnlyAfterAFailedStart(t *testing.T) {
	p := clienttest.Paths(t)
	s := &sleeps{}
	opts := options(t, p)
	opts.FailedStartWait = 30 * time.Second
	opts.Sleep = s.sleep
	r := start(t, opts)

	if err := Run(context.Background(), opts); !errors.Is(err, ErrRunning) {
		t.Fatalf("second Run = %v, want ErrRunning", err)
	}
	r.cancel()
	if err := r.result(t); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 0 {
		t.Errorf("waits = %v, want none", s.got)
	}
}

// The wait ends early when wispd is asked to stop.
func TestWaitAfterAFailedStartEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		WaitAfterFailedStart(ctx, Options{FailedStartWait: time.Hour})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait didn't end with its context")
	}
}

// gate is test/gate's: its activity one waits at it until the test opens
// it, and each activity counts its runs.
type gate struct {
	reached chan struct{} // closed when one first waits
	opened  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	ran     map[string]int
}

func (g *gate) runs(name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ran[name]
}

// gateFlow is test/gate: two checked activities, one and two, whose
// probes say they didn't happen; one waits at g.
func gateFlow(g *gate) run.Workflow {
	step := func(name string) activity.Def {
		return activity.Def{
			Kind: activity.Checked,
			Do: func(context.Context, activity.Call) (any, error) {
				g.mu.Lock()
				g.ran[name]++
				g.mu.Unlock()
				if name == "one" {
					g.once.Do(func() { close(g.reached) })
					<-g.opened
				}
				return nil, nil
			},
			Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
		}
	}
	return run.Workflow{Name: "test/gate", Version: 1, Activities: map[string]activity.Def{"one": step("one"), "two": step("two")}}
}

// storeInterrupted writes a test/gate run into p's store, running with
// nothing done, as a process that has stopped left it, and gives its id.
func storeInterrupted(t *testing.T, p client.Paths) run.ID {
	t.Helper()
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	id, key := qid.NewOf[qid.Run](now), qid.NewOf[qid.Task](now).Qid()
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "test/gate", Version: 1, TaskID: key, Task: "feat-x",
		Caller: actor.Actor{Kind: actor.User}, Env: []string{"PATH=" + os.Getenv("PATH")}, State: run.Running,
		// This process, at a start time it never had: a process that has stopped.
		Owner:     run.Owner{PID: os.Getpid(), Started: "Thu Jan  1 00:00:00 1970"},
		StartedAt: now, UpdatedAt: now,
		Activities: []activity.Row{
			{Seq: 1, Name: "one", Kind: activity.Checked, State: activity.Pending},
			{Seq: 2, Name: "two", Kind: activity.Checked, State: activity.Pending},
		},
	}
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := run.Insert(tx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Take(tx, string(key), id.Qid()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

// readRun reads the run id from p's store.
func readRun(t *testing.T, p client.Paths, id run.ID) run.Run {
	t.Helper()
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := run.Get(st.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// wispd resumes the runs a stopped process left when it starts. Asked to
// restart, it lets each finish its current activity and releases it, and
// only then returns ErrRestart, which exits 75; the next wispd finishes
// it, without doing again what was done.
func TestARestartReleasesRunsThenExits75(t *testing.T) {
	p := clienttest.Paths(t)
	g := &gate{reached: make(chan struct{}), opened: make(chan struct{}), ran: map[string]int{}}
	id := storeInterrupted(t, p)
	opts := options(t, p)
	opts.Workflows = []run.Workflow{gateFlow(g)}
	r := start(t, opts)
	select {
	case <-g.reached:
	case <-time.After(wait):
		t.Fatal("wispd didn't resume the run it found interrupted")
	}
	if err := client.New(p.Socket).Do(context.Background(), client.CommandBudget, http.MethodPost, wire.PathRestart, nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-r.done:
		r.done <- err
		close(g.opened)
		t.Fatalf("Run returned %v while its run's activity ran", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(g.opened)
	err := r.result(t)
	if !errors.Is(err, ErrRestart) || ExitCode(err) != 75 {
		t.Fatalf("Run = %v (exit %d), want ErrRestart, 75", err, ExitCode(err))
	}
	got := readRun(t, p, id)
	if got.State != run.Running || got.Owner != (run.Owner{}) || got.Activities[0].State != activity.Done ||
		got.Activities[1].State != activity.Pending {
		t.Fatalf("after the restart the run = %s, owner %+v, %s %s; want running, no owner, one done, two not begun",
			got.State, got.Owner, got.Activities[0].State, got.Activities[1].State)
	}

	start(t, opts)
	eventually(t, "the next wispd didn't finish the run", func() bool { return readRun(t, p, id).State == run.Completed })
	if g.runs("one") != 1 || g.runs("two") != 1 {
		t.Errorf("one ran %d times and two %d, want once each", g.runs("one"), g.runs("two"))
	}
}

// With ManualResume, wispd leaves the runs a stopped process left as they
// are, and says so once: a test's fixture keeps its interrupted runs.
func TestManualResumeLeavesTheUnfinishedRuns(t *testing.T) {
	p := clienttest.Paths(t)
	g := &gate{reached: make(chan struct{}), opened: make(chan struct{}), ran: map[string]int{}}
	close(g.opened)
	id := storeInterrupted(t, p)
	opts := options(t, p)
	opts.Workflows = []run.Workflow{gateFlow(g)}
	opts.ManualResume = true
	l := &logs{}
	opts.Logf = l.logf
	start(t, opts)
	time.Sleep(100 * time.Millisecond) // a resumed run would have run one by now
	if got := readRun(t, p, id); got.State != run.Running || g.runs("one") != 0 {
		t.Errorf("the run is %s, one ran %d times; want it left running, nothing run", got.State, g.runs("one"))
	}
	if want := "wispd: leaving the unfinished runs as they are (WISP_TEST_RESUME=manual)"; !strings.Contains(l.String(), want) {
		t.Errorf("wispd's log lacks %q:\n%s", want, l)
	}
}

// wispd imports the old JSON records (Options.LegacyDir) as it starts,
// before it serves, as the first command used to (7b-5 F25), and moves
// their folder aside; what it did goes to its log.
func TestRunImportsTheOldRecordsBeforeItServes(t *testing.T) {
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.LegacyDir = filepath.Join(opts.Home, "records")
	if err := os.MkdirAll(opts.LegacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(opts.Home, "old", "backend", "a")
	record := `{"name":"a","repo":"github.com/acme/backend","repo_name":"backend","worktree_path":"` + gone + `","created_at":"2026-07-20T19:39:50Z"}`
	if err := os.WriteFile(filepath.Join(opts.LegacyDir, "a.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.Ready = func() {
		st, err := sqlite.OpenCurrent(p.DB)
		if err != nil {
			t.Error(err)
			return
		}
		defer st.Close()
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM task WHERE name = 'backend/a'`).Scan(&n); err != nil || n != 1 {
			t.Errorf("serving with backend/a recorded %d times (%v), want once", n, err)
		}
	}
	start(t, opts)
	if _, err := os.Stat(opts.LegacyDir + ".bak"); err != nil {
		t.Errorf("the records weren't moved aside: %v", err)
	}
	want := "imported 1 old records into " + p.DB + " (1 whose worktree is missing); the JSON records are kept in " + opts.LegacyDir + ".bak"
	if l.count(want) != 1 {
		t.Errorf("the log lacks %q:\n%s", want, l)
	}
}

// An old record that doesn't import leaves wispd serving: the failure is
// logged and the records stay where they are, for the next start.
func TestRunServesWhenTheOldRecordsDontImport(t *testing.T) {
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.LegacyDir = filepath.Join(opts.Home, "records")
	if err := os.MkdirAll(opts.LegacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opts.LegacyDir, "a.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	served := false
	opts.Ready = func() { served = true }
	start(t, opts)
	if !served {
		t.Error("wispd didn't serve after the import failed")
	}
	if l.count("importing old records from "+opts.LegacyDir+": ") != 1 {
		t.Errorf("the log lacks the import's failure:\n%s", l)
	}
	if _, err := os.Stat(filepath.Join(opts.LegacyDir, "a.json")); err != nil {
		t.Errorf("the record didn't stay for the next start: %v", err)
	}
	if _, err := os.Stat(opts.LegacyDir + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the records were moved aside: %v", err)
	}
}

// With no folder of old records, wispd imports nothing and says nothing
// of it.
func TestRunWithNoOldRecordsImportsNothing(t *testing.T) {
	p := clienttest.Paths(t)
	l := &logs{}
	opts := options(t, p)
	opts.Logf = l.logf
	opts.LegacyDir = filepath.Join(opts.Home, "records")
	start(t, opts)
	if n := l.count("old records"); n != 0 {
		t.Errorf("the log speaks of old records:\n%s", l)
	}
}
