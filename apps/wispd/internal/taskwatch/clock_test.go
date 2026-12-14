package taskwatch

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeClock is a Clock the tests move by hand (advance): an After fires
// when the clock reaches it. It counts the After calls made, and keeps
// the times of those still waiting, so a test can wait until Run has
// armed a timer before it moves the clock (waitArmed, waitMade).
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiting []fakeTimer
	made    int
	hold    chan struct{} // while set, Now waits for it to close
}

type fakeTimer struct {
	at time.Time
	c  chan time.Time
}

func newFakeClock(at time.Time) *fakeClock { return &fakeClock{now: at} }

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// holdNow makes Now wait until the returned func is called, so a test
// can keep Run busy.
func (f *fakeClock) holdNow() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hold := make(chan struct{})
	f.hold = hold
	return func() {
		f.mu.Lock()
		f.hold = nil
		f.mu.Unlock()
		close(hold)
	}
}

func (f *fakeClock) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made++
	c := make(chan time.Time, 1)
	if d <= 0 {
		c <- f.now
		return c
	}
	f.waiting = append(f.waiting, fakeTimer{at: f.now.Add(d), c: c})
	return c
}

// advance moves the clock d on, fires every timer it reaches, and says
// how many it fired.
func (f *fakeClock) advance(d time.Duration) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	fired := 0
	f.waiting = slices.DeleteFunc(f.waiting, func(t fakeTimer) bool {
		if t.at.After(f.now) {
			return false
		}
		t.c <- f.now
		fired++
		return true
	})
	return fired
}

// count is how many After calls were made so far.
func (f *fakeClock) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.made
}

// armed says whether a timer waits to fire at at.
func (f *fakeClock) armed(at time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.waiting, func(t fakeTimer) bool { return t.at.Equal(at) })
}

// pending is the times of the timers still waiting.
func (f *fakeClock) pending() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ts []time.Time
	for _, t := range f.waiting {
		ts = append(ts, t.at)
	}
	return ts
}

// waitArmed waits until a timer waits to fire at at.
func (f *fakeClock) waitArmed(t *testing.T, at time.Time) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f.armed(at) {
		if time.Now().After(deadline) {
			t.Fatalf("no timer for %v; waiting: %v", at, f.pending())
		}
		time.Sleep(time.Millisecond)
	}
}
