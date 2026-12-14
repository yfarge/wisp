package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// fakeClock is Ensure's clock in these tests: each Sleep moves it on at once,
// then calls onSleep with how many sleeps there have been.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	slept   int
	onSleep func(n int)
}

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.slept++
	n, f := c.slept, c.onSleep
	c.mu.Unlock()
	if f != nil {
		f(n)
	}
	return ctx.Err()
}

func (c *fakeClock) sleeps() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.slept
}

// counter counts calls to a kick or a restart, and runs do on each.
type counter struct {
	mu sync.Mutex
	n  int
	do func() error
}

func (c *counter) call() error {
	c.mu.Lock()
	c.n++
	do := c.do
	c.mu.Unlock()
	if do != nil {
		return do()
	}
	return nil
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// daemonStub answers version with its build, and POST /v1/restart with 202
// and then onRestart. With noRestart it has no restart route, as a 7a wispd.
type daemonStub struct {
	mu        sync.Mutex
	build     string
	restarts  int
	noRestart bool
	onRestart func(s *daemonStub)
}

func (s *daemonStub) setBuild(b string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.build = b
}

func (s *daemonStub) restarted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restarts
}

func (s *daemonStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == wire.PathVersion:
		s.mu.Lock()
		v := wire.Version{Build: s.build, API: wire.API, MinAPI: wire.MinAPI, PID: 1}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(v)
	case r.Method == http.MethodPost && r.URL.Path == wire.PathRestart && !s.noRestart:
		s.mu.Lock()
		s.restarts++
		f := s.onRestart
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{}\n"))
		if f != nil {
			f(s)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no route for " + r.Method + " " + r.URL.Path})
	}
}

// serveAt serves h on p's socket until stop or the end of the test.
func serveAt(t *testing.T, p client.Paths, h http.Handler) (stop func()) {
	t.Helper()
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Error(err)
		return func() {}
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	var once sync.Once
	stop = func() { once.Do(func() { _ = srv.Close() }) }
	t.Cleanup(stop)
	return stop
}

const ensureWait = 2 * time.Second

// self is the wisp these tests' clients are; launchd runs it unless a test
// says otherwise.
const self = "/opt/wisp/bin/wisp"

// launcher kicks and restarts with the counters, and says launchd runs program.
func launcher(kick, restart *counter, program string) client.Launcher {
	return client.Launcher{
		Kick:    kick.call,
		Restart: restart.call,
		Program: func() (string, error) { return program, nil },
		Self:    self,
	}
}

func TestEnsureReturnsAtOnceWhenUp(t *testing.T) {
	p := clienttest.Stub(t, &daemonStub{build: "b1"})
	clock := newClock()
	var kick, restart counter
	v, err := client.New(p.Socket, client.WithBuild("b1"), client.WithClock(clock)).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if err != nil || v.Build != "b1" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if kick.count() != 0 || restart.count() != 0 || clock.sleeps() != 0 {
		t.Errorf("kicks %d, restarts %d, sleeps %d; want none", kick.count(), restart.count(), clock.sleeps())
	}
}

func TestEnsureKicksThenWaits(t *testing.T) {
	p := clienttest.Paths(t)
	clock := newClock()
	// launchd takes 300 ms of the clock to start wispd after the kick.
	kick := counter{do: func() error {
		clock.onSleep = func(n int) {
			if n == 6 {
				serveAt(t, p, &daemonStub{build: "b1"})
			}
		}
		return nil
	}}
	var restart counter
	v, err := client.New(p.Socket, client.WithBuild("b1"), client.WithClock(clock)).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if err != nil || v.Build != "b1" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if kick.count() != 1 {
		t.Errorf("kicked %d times, want 1", kick.count())
	}
	if clock.sleeps() != 6 {
		t.Errorf("slept %d times, want 6: it answers after the 6th", clock.sleeps())
	}
}

func TestEnsureGivesUpAfterTheWait(t *testing.T) {
	p := clienttest.Paths(t)
	clock := newClock()
	start := clock.Now()
	var kick, restart counter
	_, err := client.New(p.Socket, client.WithClock(clock)).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if !errors.Is(err, client.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if kick.count() != 1 {
		t.Errorf("kicked %d times, want 1", kick.count())
	}
	if waited := clock.Now().Sub(start); waited < ensureWait || waited > ensureWait+50*time.Millisecond {
		t.Errorf("waited %s of the clock, want %s", waited, ensureWait)
	}
	if want := int(ensureWait / (50 * time.Millisecond)); clock.sleeps() != want {
		t.Errorf("asked again %d times, want every 50 ms: %d", clock.sleeps(), want)
	}
}

func TestEnsureEndsOnKicksError(t *testing.T) {
	p := clienttest.Paths(t)
	clock := newClock()
	boom := errors.New("boom")
	kick := counter{do: func() error { return boom }}
	var restart counter
	_, err := client.New(p.Socket, client.WithClock(clock)).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want kick's", err)
	}
	if clock.sleeps() != 0 {
		t.Errorf("slept %d times after kick failed", clock.sleeps())
	}
}

func TestEnsureRestartsADaemonOfAnotherBuild(t *testing.T) {
	s := &daemonStub{build: "old", onRestart: func(s *daemonStub) { s.setBuild("new") }}
	p := clienttest.Stub(t, s)
	var kick, restart counter
	v, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(newClock())).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if err != nil || v.Build != "new" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if s.restarted() != 1 {
		t.Errorf("POST /v1/restart came %d times, want 1", s.restarted())
	}
	if kick.count() != 0 || restart.count() != 0 {
		t.Errorf("kicks %d, launchctl restarts %d; want none", kick.count(), restart.count())
	}
}

// Once the old wispd has gone, Ensure kicks again, so launchd starts the new
// one without waiting out its throttle.
func TestEnsureKicksAgainOnceTheRestartedDaemonHasGone(t *testing.T) {
	p := clienttest.Paths(t)
	var stop func()
	old := &daemonStub{build: "old", onRestart: func(*daemonStub) { go stop() }}
	stop = serveAt(t, p, old)
	kick := counter{do: func() error {
		serveAt(t, p, &daemonStub{build: "new"})
		return nil
	}}
	var restart counter
	v, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(newClock())).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if err != nil || v.Build != "new" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if old.restarted() != 1 || kick.count() != 1 || restart.count() != 0 {
		t.Errorf("restart requests %d, kicks %d, launchctl restarts %d; want 1, 1, 0", old.restarted(), kick.count(), restart.count())
	}
}

// A 7a wispd has no /v1/restart: Ensure has launchd restart it.
func TestEnsureRestartsADaemonWithoutTheRouteThroughLaunchd(t *testing.T) {
	s := &daemonStub{build: "old", noRestart: true}
	p := clienttest.Stub(t, s)
	var kick counter
	restart := counter{do: func() error { s.setBuild("new"); return nil }}
	v, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(newClock())).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	if err != nil || v.Build != "new" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if restart.count() != 1 || kick.count() != 0 {
		t.Errorf("launchctl restarts %d, kicks %d; want 1, 0", restart.count(), kick.count())
	}
}

func TestEnsureGivesUpOnADaemonThatStaysAnotherBuild(t *testing.T) {
	s := &daemonStub{build: "old"}
	p := clienttest.Stub(t, s)
	clock := newClock()
	var kick, restart counter
	_, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(clock)).
		Ensure(context.Background(), launcher(&kick, &restart, self), ensureWait)
	var stale *client.StaleError
	var skew *client.SkewError
	if !errors.As(err, &stale) || !errors.As(err, &skew) || skew.DaemonBuild != "old" {
		t.Fatalf("err = %v, want a *StaleError carrying the skew", err)
	}
	if want := skew.Summary() + "; " + client.SkewAdvice(self, self); err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if s.restarted() != 1 {
		t.Errorf("POST /v1/restart came %d times, want once", s.restarted())
	}
	if want := int(ensureWait / (50 * time.Millisecond)); clock.sleeps() != want {
		t.Errorf("asked again %d times, want %d", clock.sleeps(), want)
	}
}

// A restart can't help when launchd runs another wisp: it would bring back
// the same build. Ensure says so at once, as wisp daemon status does.
func TestEnsureLeavesADaemonLaunchdRunsForAnotherWisp(t *testing.T) {
	for _, tc := range []struct {
		name    string
		program func() (string, error)
		want    string // the program SkewAdvice is given
	}{
		{"another wisp", func() (string, error) { return "/elsewhere/wisp", nil }, "/elsewhere/wisp"},
		{"not loaded", func() (string, error) { return "", nil }, ""},
		{"launchd unknown", func() (string, error) { return "", errors.New("no launchctl") }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &daemonStub{build: "old", onRestart: func(s *daemonStub) { s.setBuild("new") }}
			p := clienttest.Stub(t, s)
			clock := newClock()
			var kick, restart counter
			l := launcher(&kick, &restart, "")
			l.Program = tc.program
			_, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(clock)).
				Ensure(context.Background(), l, ensureWait)
			var stale *client.StaleError
			if !errors.As(err, &stale) || errors.Is(err, client.ErrUnavailable) {
				t.Fatalf("err = %v, want a *StaleError", err)
			}
			if want := stale.Skew.Summary() + "; " + client.SkewAdvice(tc.want, self); err.Error() != want {
				t.Errorf("err = %q, want %q", err, want)
			}
			if s.restarted() != 0 || restart.count() != 0 || kick.count() != 0 || clock.sleeps() != 0 {
				t.Errorf("restart requests %d, launchctl restarts %d, kicks %d, sleeps %d; want none",
					s.restarted(), restart.count(), kick.count(), clock.sleeps())
			}
		})
	}
}

// A wisp whose own executable was replaced since it started is the old
// build: the wispd answering is the new one, launched from the same path.
// Ensure leaves it running, and says this wisp was replaced, rather than
// restart the new wispd onto the same new build.
func TestEnsureLeavesTheWispdOfTheBuildThatReplacedThisWisp(t *testing.T) {
	s := &daemonStub{build: "new"}
	p := clienttest.Stub(t, s)
	clock := newClock()
	var kick, restart counter
	l := launcher(&kick, &restart, self)
	l.Replaced = func() bool { return true }
	_, err := client.New(p.Socket, client.WithBuild("old"), client.WithClock(clock)).
		Ensure(context.Background(), l, ensureWait)
	var stale *client.StaleError
	if !errors.As(err, &stale) || errors.Is(err, client.ErrUnavailable) {
		t.Fatalf("err = %v, want a *StaleError", err)
	}
	if want := stale.Skew.Summary() + "; " + self + " was replaced since this wisp started: run the command again"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if s.restarted() != 0 || restart.count() != 0 || kick.count() != 0 || clock.sleeps() != 0 {
		t.Errorf("restart requests %d, launchctl restarts %d, kicks %d, sleeps %d; want none",
			s.restarted(), restart.count(), kick.count(), clock.sleeps())
	}
}

// One whose executable is still the one it started from restarts a wispd
// of another build, as before.
func TestEnsureRestartsWhenThisWispIsStillOnDisk(t *testing.T) {
	s := &daemonStub{build: "old", onRestart: func(s *daemonStub) { s.setBuild("new") }}
	p := clienttest.Stub(t, s)
	var kick, restart counter
	l := launcher(&kick, &restart, self)
	l.Replaced = func() bool { return false }
	if v, err := client.New(p.Socket, client.WithBuild("new"), client.WithClock(newClock())).
		Ensure(context.Background(), l, ensureWait); err != nil || v.Build != "new" {
		t.Fatalf("Ensure = %+v, %v", v, err)
	}
	if s.restarted() != 1 {
		t.Errorf("POST /v1/restart came %d times, want 1", s.restarted())
	}
}

func TestEnsureEndsWhenTheCallersContextEnds(t *testing.T) {
	p := clienttest.Paths(t)
	clock := newClock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock.onSleep = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	var kick, restart counter
	_, err := client.New(p.Socket, client.WithClock(clock)).Ensure(ctx, launcher(&kick, &restart, self), ensureWait)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if clock.sleeps() != 3 {
		t.Errorf("slept %d times, want 3: it stops once ctx ends", clock.sleeps())
	}
}
