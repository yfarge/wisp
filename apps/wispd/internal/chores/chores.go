// Package chores is wispd's timed work, the glue between a timer and the
// domains that do the work (Decision 38). Schedule runs each Chore on a
// timer of its own, and Poke runs one soon:
//   - status (Status) checks the panes every 5 s;
//   - notify (Notify) asks for the notes due every 250 ms;
//   - events (Events) prunes an agent's activity from the event log, the
//     hook inbox and the ended tool calls, hourly;
//   - purge (Purge) runs wisp _purge, at background priority, at the
//     start, hourly, and when a remove, an add or a migrate pokes it;
//   - backup (Backup) takes the day's backup at the start and hourly;
//   - snapshot (Snapshot) captures the running sessions 500 ms after the
//     last POST /v1/snapshot;
//   - history (History) keeps seven days of status history, hourly;
//   - sweep (Sweep) deletes the runs that ended over 30 days before,
//     hourly;
//   - config (Reload) reads config.toml again when it changes, checked
//     every 2 s;
//   - logs (Logs) rotates wispd.log past 10 MB, at the start and daily.
//
// A chore's lasting error is logged once. As wispd stops, Wait waits for
// each chore's run in flight its StopWait at most: 2 s unless the chore
// sets its own (the purge 3 s, the backup 10 s).
package chores

import (
	"context"
	"sync"
	"time"
)

// Chore is one of wispd's chores: Run, on its own timer, one run at a
// time. Every is its period, 0 for no timer; AtStart runs it as Schedule
// starts, else first after Every. A Poke runs it at once, or, when After
// is set, once no poke has come for After, so a burst of pokes is one
// run; one still settling as Schedule's context ends runs then, with a
// context that ends after its StopWait. The period counts from the start of a run its timer began, and a poke's run
// leaves the timer as it is.
type Chore struct {
	Name    string
	Every   time.Duration
	AtStart bool
	After   time.Duration
	Run     func(ctx context.Context) error
	// StopWait is how long Wait, once Schedule's context ends, waits for
	// the run in flight, and how long a run still settling then may take
	// (0 means 2 s).
	StopWait time.Duration
}

// defaultStopWait is a chore's StopWait when it sets none: a hung tmux
// can hold a status pass for good. It keeps wispd's stop well inside its
// server's 5 s grace, and launchd's patience.
const defaultStopWait = 2 * time.Second

// stopWait is c's StopWait, defaultStopWait when it sets none.
func stopWait(c Chore) time.Duration {
	if c.StopWait > 0 {
		return c.StopWait
	}
	return defaultStopWait
}

// Scheduler runs the chores Schedule was given until its context ends.
type Scheduler struct {
	pokes map[string]chan struct{}
	wg    sync.WaitGroup
}

// Schedule runs each chore on its own timer, one run at a time, logging
// its errors once per new error, as "<name>: <error>", until ctx ends; now
// tells the time a period counts from. Poke runs one soon (the purge after
// a remove). Wait waits for the runs in hand to end, each for its
// chore's StopWait at most.
func Schedule(ctx context.Context, cs []Chore, now func() time.Time, logf func(string, ...any)) *Scheduler {
	return schedule(ctx, cs, realTimers{now: now}, logf)
}

func schedule(ctx context.Context, cs []Chore, clock timers, logf func(string, ...any)) *Scheduler {
	s := &Scheduler{pokes: map[string]chan struct{}{}}
	o := &once{}
	for _, c := range cs {
		poke := make(chan struct{}, 1) // pokes while one waits are one
		s.pokes[c.Name] = poke
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			loop(ctx, c, poke, clock, o, logf)
		}()
		s.wg.Go(func() { await(ctx, c, stopped, clock, logf) })
	}
	return s
}

// await returns once c's loop has stopped, or c's StopWait after ctx
// ends. A
// run still going then, such as one stuck on a hung tmux, is left to
// return on its own, and nobody waits for it.
func await(ctx context.Context, c Chore, stopped <-chan struct{}, clock timers, logf func(string, ...any)) {
	select {
	case <-stopped:
		return
	case <-ctx.Done():
	}
	wait := stopWait(c)
	t := clock.NewTimer(wait)
	defer t.Stop()
	select {
	case <-stopped:
	case <-t.C():
		if logf != nil {
			logf("%s: the run in flight didn't return within %v; stopping without it", c.Name, wait)
		}
	}
}

// Poke asks for a run of the chore name soon; a chore it doesn't run, or
// one poked already and not run since, takes nothing more.
func (s *Scheduler) Poke(name string) {
	if poke, ok := s.pokes[name]; ok {
		select {
		case poke <- struct{}{}:
		default:
		}
	}
}

// Wait waits for every chore to stop, once Schedule's context has ended:
// a chore poked and still settling (After) runs once more first. It waits
// for each chore's StopWait at most, logging `<name>: the run in flight
// didn't return within <its StopWait>; stopping without it` for one that
// didn't stop.
func (s *Scheduler) Wait() { s.wg.Wait() }

// loop runs c on its timer and its pokes until ctx ends.
func loop(ctx context.Context, c Chore, poke <-chan struct{}, clock timers, o *once, logf func(string, ...any)) {
	var due, settled timer
	defer func() {
		for _, t := range []timer{due, settled} {
			if t != nil {
				t.Stop()
			}
		}
	}()
	run := func() {
		err := c.Run(ctx)
		if ctx.Err() == nil { // a run cut short as wispd stops says nothing
			o.result(logf, c.Name, err)
		}
	}
	// arm sets c's timer for its next run, Every after began.
	arm := func(began time.Time) {
		if c.Every > 0 {
			due = clock.NewTimer(max(0, began.Add(c.Every).Sub(clock.Now())))
		}
	}
	began := clock.Now()
	if c.AtStart && ctx.Err() == nil {
		run()
	}
	arm(began)
	for {
		select {
		case <-ctx.Done():
			if settled != nil {
				// A run asked for and still settling is run now, as
				// wispd stops: the snapshot tmux's hooks last asked for.
				// Its context ends once c's StopWait has passed, so a hung
				// tmux there is killed, not left behind.
				last, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWait(c))
				err := c.Run(last)
				cancel()
				o.result(logf, c.Name, err)
			}
			return
		case <-chanOf(due):
			began := clock.Now()
			run()
			arm(began)
		case <-poke:
			if c.After <= 0 {
				run()
				continue
			}
			if settled != nil {
				settled.Stop()
			}
			settled = clock.NewTimer(c.After)
		case <-chanOf(settled):
			settled = nil
			run()
		}
	}
}

// chanOf is t's channel, nil (never ready) for no timer.
func chanOf(t timer) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C()
}

// timers are the clock a Scheduler tells the time and waits by; tests
// move theirs by hand.
type timers interface {
	Now() time.Time
	NewTimer(d time.Duration) timer
}

// timer is a time.Timer, as timers make it.
type timer interface {
	C() <-chan time.Time
	Stop() bool
}

// realTimers are the clock: now, and time.Timer.
type realTimers struct{ now func() time.Time }

func (r realTimers) Now() time.Time { return r.now() }

func (realTimers) NewTimer(d time.Duration) timer { return realTimer{time.NewTimer(d)} }

type realTimer struct{ t *time.Timer }

func (r realTimer) C() <-chan time.Time { return r.t.C }
func (r realTimer) Stop() bool          { return r.t.Stop() }

// once logs a step's error unless it is the one the step last logged; a
// success clears it, so the same error coming back is logged again.
type once struct {
	mu   sync.Mutex
	last map[string]string
}

func (o *once) result(logf func(string, ...any), step string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil {
		delete(o.last, step)
		return
	}
	if o.last[step] == err.Error() {
		return
	}
	if o.last == nil {
		o.last = map[string]string{}
	}
	o.last[step] = err.Error()
	if logf != nil {
		logf("%s: %v", step, err)
	}
}
