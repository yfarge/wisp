package chores

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// started records the commands the purge chore runs, and empties the
// trash as _purge would.
type started struct {
	mu    sync.Mutex
	argvs [][]string
	trash string
	ran   chan struct{}
}

func (s *started) run(_ context.Context, argv []string) error {
	s.mu.Lock()
	s.argvs = append(s.argvs, argv)
	s.mu.Unlock()
	entries, _ := os.ReadDir(s.trash)
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(s.trash, e.Name()))
	}
	s.ran <- struct{}{}
	return nil
}

func (s *started) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.argvs)
}

// The purge chore runs _purge (trash.PurgeCommand) as wispd's child at its
// start, hourly, and when a remove pokes it, each time the trash holds
// anything: an empty trash starts nothing.
func TestTrashIsPurgedAfterARemoveAndHourly(t *testing.T) {
	if PurgeEvery != time.Hour {
		t.Errorf("PurgeEvery = %v, want 1h", PurgeEvery)
	}
	tasks := t.TempDir()
	trash := filepath.Join(tasks, ".trash")
	put := func(name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(trash, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put("backend-old-20260101-000000")
	s := &started{trash: trash, ran: make(chan struct{}, 10)}
	p := &Purge{
		Dirs:    func() []string { return []string{trash, filepath.Join(t.TempDir(), "old", ".trash")} },
		Command: func() []string { return []string{"/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"} },
		Start:   s.run,
	}
	c := p.Chore()
	if c.Name != "purge" || c.Every != PurgeEvery || !c.AtStart {
		t.Errorf("the purge chore = %q every %v, at start %v; want purge, hourly, at start", c.Name, c.Every, c.AtStart)
	}
	f, l := newFakeTimers(t0), &logged{}
	wait := func(what string) {
		t.Helper()
		select {
		case <-s.ran:
		case <-time.After(5 * time.Second):
			t.Fatalf("no purge %s", what)
		}
	}
	sch := scheduled(t, f, l, c)
	wait("at the start")
	if want := []string{"/usr/sbin/taskpolicy", "-b", "/u/bin/wisp", "_purge"}; !slices.Equal(s.argvs[0], want) {
		t.Errorf("ran %q, want %q", s.argvs[0], want)
	}

	put("backend-feat-20261213-120000") // a remove trashed it, then poked
	sch.Poke("purge")
	wait("after the remove")

	put("frontend-x-20261213-130000")
	f.waitMade(t, 1)
	f.advance(time.Hour)
	wait("an hour on")
	if n := s.count(); n != 3 {
		t.Errorf("%d purges, want 3", n)
	}

	f.waitMade(t, 2)
	f.advance(time.Hour) // nothing in the trash
	f.waitMade(t, 3)
	if n := s.count(); n != 3 {
		t.Errorf("%d purges with the trash empty, want none more", n-3)
	}
	if got := l.all(); len(got) != 0 {
		t.Errorf("logged %q, want nothing", got)
	}
}

// As wispd stops, the purge chore's run is waited for past RunChild's
// SIGKILL, which comes 2 s after its SIGTERM, so a _purge that ignores
// SIGTERM is killed before wispd exits, not left running.
func TestWispdWaitsForThePurgePastItsKill(t *testing.T) {
	if PurgeStopWait != 3*time.Second {
		t.Errorf("PurgeStopWait = %v, want 3s", PurgeStopWait)
	}
	if c := (&Purge{}).Chore(); c.StopWait != PurgeStopWait {
		t.Errorf("the purge chore's StopWait = %v, want PurgeStopWait", c.StopWait)
	}
}

// A purge that runs past its limit (PurgeLimit, an hour) is stopped, so
// one stuck on a hung disk doesn't hold back every later purge, and the
// chore says so; the next purge starts afresh. One stopped as wispd stops
// isn't past its limit.
func TestAPurgePastItsLimitIsStopped(t *testing.T) {
	if PurgeLimit != time.Hour {
		t.Errorf("PurgeLimit = %v, want 1h", PurgeLimit)
	}
	trash := filepath.Join(t.TempDir(), ".trash")
	if err := os.MkdirAll(filepath.Join(trash, "backend-old-20260101-000000"), 0o755); err != nil {
		t.Fatal(err)
	}
	var ended error
	hangs := func(ctx context.Context, argv []string) error { // a _purge that never finishes
		<-ctx.Done()
		ended = ctx.Err()
		return errors.New("signal: terminated")
	}
	p := &Purge{Dirs: func() []string { return []string{trash} }, Command: func() []string { return []string{"wisp", "_purge"} },
		Start: hangs, Limit: 50 * time.Millisecond}
	began := time.Now()
	err := p.Run(context.Background())
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the purge ran %s, want it stopped at its limit", took)
	}
	if !errors.Is(ended, context.DeadlineExceeded) {
		t.Errorf("the purge's context ended with %v, want its deadline", ended)
	}
	if err == nil || !strings.Contains(err.Error(), "ran past its limit of 50ms") {
		t.Errorf("Run = %v, want it to say the purge ran past its limit", err)
	}

	ctx, stop := context.WithCancel(context.Background())
	p.Limit = time.Hour
	go stop()
	if err := p.Run(ctx); err != nil && strings.Contains(err.Error(), "limit") {
		t.Errorf("a purge stopped with wispd: %v, want no word of its limit", err)
	}
}
