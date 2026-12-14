package chores

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeTimers is a clock and timers the tests move by hand (advance): a
// timer fires when the clock reaches it. made counts the timers made, so
// a test can wait for the scheduler to take a poke or arm its next run.
type fakeTimers struct {
	mu      sync.Mutex
	now     time.Time
	waiting []*fakeTimer
	made    int
}

type fakeTimer struct {
	f  *fakeTimers
	at time.Time
	c  chan time.Time
}

func newFakeTimers(at time.Time) *fakeTimers { return &fakeTimers{now: at} }

func (f *fakeTimers) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeTimers) NewTimer(d time.Duration) timer {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made++
	t := &fakeTimer{f: f, at: f.now.Add(d), c: make(chan time.Time, 1)}
	if d <= 0 {
		t.c <- f.now
		return t
	}
	f.waiting = append(f.waiting, t)
	return t
}

func (t *fakeTimer) C() <-chan time.Time { return t.c }

func (t *fakeTimer) Stop() bool {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	n := len(t.f.waiting)
	t.f.waiting = slices.DeleteFunc(t.f.waiting, func(w *fakeTimer) bool { return w == t })
	return len(t.f.waiting) < n
}

// advance moves the clock d on, and fires every timer it reaches.
func (f *fakeTimers) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	f.waiting = slices.DeleteFunc(f.waiting, func(t *fakeTimer) bool {
		if t.at.After(f.now) {
			return false
		}
		t.c <- f.now
		return true
	})
}

// made is how many timers were made so far.
func (f *fakeTimers) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.made
}

// waitMade waits until n timers were made.
func (f *fakeTimers) waitMade(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d timers made, want %d", f.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// poke pokes name in s and waits until the scheduler has taken it: a
// poke of a chore that waits After makes its timer.
func (f *fakeTimers) poke(t *testing.T, s *Scheduler, name string) {
	t.Helper()
	n := f.count()
	s.Poke(name)
	f.waitMade(t, n+1)
}

// runs counts a chore's runs, and tells each one on ran.
type runs struct {
	mu  sync.Mutex
	n   int
	ran chan struct{}
}

func newRuns() *runs { return &runs{ran: make(chan struct{}, 100)} }

func (r *runs) run(context.Context) error {
	r.mu.Lock()
	r.n++
	r.mu.Unlock()
	r.ran <- struct{}{}
	return nil
}

func (r *runs) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// wait waits for the next run.
func (r *runs) wait(t *testing.T, what string) {
	t.Helper()
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		t.Fatalf("no run %s", what)
	}
}

// none checks that no run comes within a short while.
func (r *runs) none(t *testing.T, what string) {
	t.Helper()
	select {
	case <-r.ran:
		t.Fatalf("a run %s", what)
	case <-time.After(50 * time.Millisecond):
	}
}

// logged collects log lines.
type logged struct {
	mu    sync.Mutex
	lines []string
}

func (l *logged) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logged) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// scheduled runs cs on f until the test ends, and waits for the chores
// to stop then.
func scheduled(t *testing.T, f *fakeTimers, l *logged, cs ...Chore) *Scheduler {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := schedule(ctx, cs, f, l.logf)
	t.Cleanup(func() {
		cancel()
		s.Wait()
	})
	return s
}
