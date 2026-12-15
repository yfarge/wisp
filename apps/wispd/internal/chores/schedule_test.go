package chores

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

// The status chore runs once at its start and then every 5 s, the notify
// chore every 250 ms: nothing else runs them.
func TestTheStatusChoreRunsOncePerFiveSeconds(t *testing.T) {
	if StatusEvery != 5*time.Second || NotifyEvery != 250*time.Millisecond {
		t.Errorf("StatusEvery, NotifyEvery = %v, %v; want 5s, 250ms", StatusEvery, NotifyEvery)
	}
	f, l, r := newFakeTimers(t0), &logged{}, newRuns()
	scheduled(t, f, l, Chore{Name: "status", Every: StatusEvery, AtStart: true, Run: r.run})
	r.wait(t, "at the start")
	for i := range 3 {
		f.waitMade(t, i+1) // the timer of the next run
		f.advance(StatusEvery - time.Millisecond)
		r.none(t, fmt.Sprintf("before %d periods", i+1))
		f.advance(time.Millisecond)
		r.wait(t, fmt.Sprintf("after %d periods", i+1))
	}
}

// A chore that doesn't run at its start runs first after its period.
func TestAChoreNotAtItsStartWaitsItsPeriod(t *testing.T) {
	f, l, r := newFakeTimers(t0), &logged{}, newRuns()
	scheduled(t, f, l, Chore{Name: "later", Every: time.Hour, Run: r.run})
	f.waitMade(t, 1)
	r.none(t, "at the start")
	f.advance(time.Hour)
	r.wait(t, "after an hour")
}

// A chore with no period runs only when poked: at once, or, with After,
// once no poke has come for After.
func TestAChoreWithNoPeriodRunsOnlyWhenPoked(t *testing.T) {
	f, l := newFakeTimers(t0), &logged{}
	now, settled := newRuns(), newRuns()
	s := scheduled(t, f, l,
		Chore{Name: "now", Run: now.run},
		Chore{Name: "settled", After: time.Second, Run: settled.run})
	now.none(t, "with no poke")
	s.Poke("now")
	now.wait(t, "once poked")
	f.poke(t, s, "settled")
	f.advance(999 * time.Millisecond)
	settled.none(t, "before After")
	f.advance(time.Millisecond)
	settled.wait(t, "After after the poke")
	s.Poke("nobody") // no such chore: nothing
}

// A chore runs one run at a time: pokes during a run make one run more,
// once it ends.
func TestAPokeDuringARunRunsItOnceMoreAfter(t *testing.T) {
	f, l := newFakeTimers(t0), &logged{}
	var inRun, overlapped atomic.Int32
	release := make(chan struct{})
	r := newRuns()
	s := scheduled(t, f, l, Chore{Name: "slow", Run: func(ctx context.Context) error {
		if inRun.Add(1) > 1 {
			overlapped.Store(1)
		}
		defer inRun.Add(-1)
		_ = r.run(ctx)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}})
	s.Poke("slow")
	r.wait(t, "once poked")
	for range 3 {
		s.Poke("slow")
	}
	release <- struct{}{}
	r.wait(t, "for the pokes during the run")
	release <- struct{}{}
	r.none(t, "a third time")
	if overlapped.Load() != 0 {
		t.Error("two runs overlapped")
	}
}

// A chore's error is logged once while it lasts, with the chore's name;
// a success clears it, so the same error coming back is logged again.
func TestAChoresLastingErrorIsLoggedOnce(t *testing.T) {
	f, l := newFakeTimers(t0), &logged{}
	var fail atomic.Bool
	fail.Store(true)
	r := newRuns()
	scheduled(t, f, l, Chore{Name: "flaky", Every: time.Minute, AtStart: true, Run: func(ctx context.Context) error {
		var err error
		if fail.Load() {
			err = errors.New("disk full")
		}
		_ = r.run(ctx)
		return err
	}})
	r.wait(t, "at the start")
	for i := range 3 {
		f.waitMade(t, i+1)
		f.advance(time.Minute)
		r.wait(t, "each minute")
	}
	fail.Store(false)
	f.waitMade(t, 4)
	f.advance(time.Minute)
	r.wait(t, "once it succeeds")
	fail.Store(true)
	f.waitMade(t, 5)
	f.advance(time.Minute)
	r.wait(t, "once it fails again")
	f.waitMade(t, 6) // logged before the next run is armed
	want := []string{"flaky: disk full", "flaky: disk full"}
	if got := l.all(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}

// Wait returns once each chore's run in hand ends with the context.
func TestTheChoresStopWithTheirContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	var ended atomic.Bool
	s := schedule(ctx, []Chore{{Name: "long", AtStart: true, Run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		ended.Store(true)
		return ctx.Err()
	}}}, newFakeTimers(t0), (&logged{}).logf)
	<-started
	cancel()
	s.Wait()
	if !ended.Load() {
		t.Error("Wait returned before the run ended")
	}
}

// A run that never returns, as a status pass stuck on a hung tmux, holds
// Wait for its StopWait, 2 s by default, at most once the context ends: then Wait logs
// that it stops without the run, and returns.
func TestWaitStopsWithoutARunThatNeverReturns(t *testing.T) {
	if defaultStopWait != 2*time.Second {
		t.Errorf("defaultStopWait = %v, want 2s", defaultStopWait)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f, l := newFakeTimers(t0), &logged{}
	started, hung := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(hung) }) // after Wait has returned
	s := schedule(ctx, []Chore{{Name: "status", AtStart: true, Run: func(context.Context) error {
		close(started)
		<-hung // a hung tmux doesn't heed ctx
		return nil
	}}}, f, l.logf)
	<-started
	cancel()
	waited := make(chan struct{})
	go func() { s.Wait(); close(waited) }()
	f.waitMade(t, 1) // the stop limit's timer
	f.advance(defaultStopWait - time.Millisecond)
	select {
	case <-waited:
		t.Fatal("Wait returned before StopWait passed")
	case <-time.After(50 * time.Millisecond):
	}
	f.advance(time.Millisecond)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait didn't return once StopWait passed")
	}
	want := []string{"status: the run in flight didn't return within 2s; stopping without it"}
	if got := l.all(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}

// A chore with a StopWait of its own is waited for that long instead.
func TestAChoresOwnStopWaitReplacesTheScheduler(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f, l := newFakeTimers(t0), &logged{}
	started, hung := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(hung) })
	s := schedule(ctx, []Chore{{Name: "purge", AtStart: true, StopWait: 3 * time.Second, Run: func(context.Context) error {
		close(started)
		<-hung
		return nil
	}}}, f, l.logf)
	<-started
	cancel()
	waited := make(chan struct{})
	go func() { s.Wait(); close(waited) }()
	f.waitMade(t, 1)
	f.advance(defaultStopWait)
	select {
	case <-waited:
		t.Fatal("Wait returned at the scheduler's StopWait, want the chore's own")
	case <-time.After(50 * time.Millisecond):
	}
	f.advance(time.Second)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait didn't return once the chore's StopWait passed")
	}
	want := []string{"purge: the run in flight didn't return within 3s; stopping without it"}
	if got := l.all(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}
