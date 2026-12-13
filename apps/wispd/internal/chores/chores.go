// Package chores is wispd's timed work, the glue between a timer and the
// domains that do the work: the status chore (Status) checks the panes
// every 5 s, the notify chore (Notify) asks for the notes due every
// 250 ms, and the events chore (Events) prunes an agent's activity from
// the event log, and the hook inbox, hourly. Each pass logs a lasting
// error once.
package chores

import (
	"context"
	"sync"
	"time"
)

// Run passes at once, then every every, until ctx ends.
func Run(ctx context.Context, every time.Duration, pass func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	RunOn(ctx, t.C, pass)
}

// RunOn passes at once, then on each tick, until ctx ends.
func RunOn(ctx context.Context, tick <-chan time.Time, pass func(context.Context)) {
	for {
		pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
	}
}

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
