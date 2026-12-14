package command

import (
	"context"
	"sync"
	"testing"
	"time"
)

// feedClock is the picker's feed's client.Clock in tests. Now is its own
// time. Sleep blocks until the test moves the time past its end
// (advanceToNext), or ctx ends; a Sleep of 0 or less returns at once and
// isn't counted. So the feed's grace and backoff run on fake time, while
// what the test waits on (a wispd starting) takes the real time it needs.
type feedClock struct {
	mu      sync.Mutex
	now     time.Time
	asleep  []*sleeper
	sleeps  int // Sleeps begun, ever
	changed chan struct{}
}

type sleeper struct {
	until time.Time
	wake  chan struct{}
}

func newFeedClock() *feedClock {
	return &feedClock{now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), changed: make(chan struct{})}
}

func (c *feedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *feedClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	c.mu.Lock()
	s := &sleeper{until: c.now.Add(d), wake: make(chan struct{})}
	c.asleep = append(c.asleep, s)
	c.sleeps++
	c.signal()
	c.mu.Unlock()
	select {
	case <-s.wake:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		for i, o := range c.asleep {
			if o == s {
				c.asleep = append(c.asleep[:i], c.asleep[i+1:]...)
				break
			}
		}
		c.signal()
		c.mu.Unlock()
		return ctx.Err()
	}
}

// signal wakes whoever waits for a change; c.mu is held.
func (c *feedClock) signal() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// began is how many Sleeps have begun.
func (c *feedClock) began() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sleeps
}

// waitSleeping waits, up to 10 s of real time, until n Sleeps are pending.
func (c *feedClock) waitSleeping(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		c.mu.Lock()
		have, changed := len(c.asleep), c.changed
		c.mu.Unlock()
		if have >= n {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("%d Sleeps pending after 10 s, want %d", have, n)
		}
	}
}

// advanceToNext moves the time to the end of the earliest pending Sleep,
// and wakes it, with any others that end by then. It returns the time
// moved by.
func (c *feedClock) advanceToNext(t *testing.T) time.Duration {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.asleep) == 0 {
		t.Fatal("no Sleep pending to move the clock to")
	}
	next := c.asleep[0].until
	for _, s := range c.asleep {
		if s.until.Before(next) {
			next = s.until
		}
	}
	moved := next.Sub(c.now)
	c.moveTo(next)
	return moved
}

// advance moves the time by d, waking each Sleep that ends by then.
func (c *feedClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moveTo(c.now.Add(d))
}

// moveTo sets the time to at, waking each Sleep that ends by then; c.mu
// is held.
func (c *feedClock) moveTo(at time.Time) {
	c.now = at
	var still []*sleeper
	for _, s := range c.asleep {
		if s.until.After(at) {
			still = append(still, s)
		} else {
			close(s.wake)
		}
	}
	c.asleep = still
	c.signal()
}
