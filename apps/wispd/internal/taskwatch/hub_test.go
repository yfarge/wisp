package taskwatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/wire"
)

var t0 = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

const (
	delay = 100 * time.Millisecond
	gap   = 250 * time.Millisecond
	every = 2 * time.Second
)

// reads is a fake Read: it returns what the test set, records when each
// read began on the fake clock, and tells each on began. With a gate,
// each read waits for release (or its ctx's end, unless stubborn).
type reads struct {
	clock    *fakeClock
	mu       sync.Mutex
	st       State
	err      error
	at       []time.Time
	began    chan int
	gate     chan struct{}
	stubborn bool
}

func (r *reads) read(ctx context.Context) (State, error) {
	r.mu.Lock()
	r.at = append(r.at, r.clock.Now())
	n := len(r.at)
	gate, stubborn := r.gate, r.stubborn
	r.mu.Unlock()
	r.began <- n
	if gate != nil {
		if stubborn {
			<-gate
		} else {
			select {
			case <-gate:
			case <-ctx.Done():
				return State{}, ctx.Err() // as a real read cut short does
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st, r.err
}

func (r *reads) set(st State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.st = st
}

func (r *reads) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *reads) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.at)
}

func (r *reads) times() []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.at)
}

// waitRead waits until n reads have begun.
func (r *reads) waitRead(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads began, want %d", r.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// release lets one gated read return.
func (r *reads) release(t *testing.T) {
	t.Helper()
	select {
	case r.gate <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("no read waits to be released")
	}
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

// count is how many lines begin with prefix.
func (l *logs) count(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// rig is a hub over a fake Read and a fake clock, its Run going until
// the test ends.
type rig struct {
	t      *testing.T
	clock  *fakeClock
	reads  *reads
	logs   *logs
	hub    *Hub
	ctx    context.Context // Run's
	cancel context.CancelFunc
	ran    chan struct{} // closed when Run returns
}

func start(t *testing.T, change ...func(*Options)) *rig {
	t.Helper()
	clock := newFakeClock(t0)
	r := &rig{t: t, clock: clock, reads: &reads{clock: clock, began: make(chan int, 1000)}, logs: &logs{}, ran: make(chan struct{})}
	o := Options{
		Epoch: "e1",
		Read:  r.reads.read,
		Clock: clock,
		Delay: delay,
		Gap:   gap,
		Every: every,
		Queue: 64,
		Logf:  r.logs.logf,
	}
	for _, f := range change {
		f(&o)
	}
	r.hub = New(o)
	r.ctx, r.cancel = context.WithCancel(t.Context())
	go func() {
		r.hub.Run(r.ctx)
		close(r.ran)
	}()
	t.Cleanup(func() {
		r.cancel()
		select {
		case <-r.ran:
		case <-time.After(5 * time.Second):
			t.Error("Run didn't return after its ctx ended")
		}
	})
	return r
}

// gate makes every read wait for release.
func (r *rig) gate(stubborn bool) {
	r.reads.mu.Lock()
	defer r.reads.mu.Unlock()
	r.reads.gate = make(chan struct{})
	r.reads.stubborn = stubborn
}

// poke pokes the hub and waits until Run has taken the poke.
func (r *rig) poke() {
	r.t.Helper()
	r.hub.Poke()
	deadline := time.Now().Add(5 * time.Second)
	for len(r.hub.pokes) > 0 {
		if time.Now().After(deadline) {
			r.t.Fatal("Run never took the poke")
		}
		time.Sleep(time.Millisecond)
	}
}

// watch watches and waits until Run has taken the watcher.
func (r *rig) watch(ctx context.Context) <-chan wire.WatchFrame {
	r.t.Helper()
	ch := r.hub.Watch(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.hub.mu.Lock()
		n := len(r.hub.inbox)
		r.hub.mu.Unlock()
		if n == 0 {
			return ch
		}
		if time.Now().After(deadline) {
			r.t.Fatal("Run never took the watcher")
		}
		time.Sleep(time.Millisecond)
	}
}

// readAfterPoke pokes the hub, moves the clock to the read it arms, and
// waits for that read to begin: Delay after the poke, and at least Gap
// after the read before.
func (r *rig) readAfterPoke() {
	r.t.Helper()
	n := r.reads.count()
	now := r.clock.Now()
	at := now.Add(delay)
	if ts := r.reads.times(); len(ts) > 0 {
		if g := ts[len(ts)-1].Add(gap); g.After(at) {
			at = g
		}
	}
	r.poke()
	r.clock.waitArmed(r.t, at)
	r.clock.advance(at.Sub(now))
	r.reads.waitRead(r.t, n+1)
}

// watchFresh watches with the gap since the last read passed, so its
// read begins at once, and returns its snapshot.
func (r *rig) watchFresh(ctx context.Context) (<-chan wire.WatchFrame, wire.WatchFrame) {
	r.t.Helper()
	if ts := r.reads.times(); len(ts) > 0 {
		if wait := ts[len(ts)-1].Add(gap).Sub(r.clock.Now()); wait > 0 {
			r.clock.advance(wait)
		}
	}
	ch := r.watch(ctx)
	f := next(r.t, ch)
	if f.Snapshot == nil {
		r.t.Fatalf("first frame = %+v, want a snapshot", f)
	}
	return ch, f
}

// settle gives a wrong Run a moment to read or send what it shouldn't.
// It proves nothing about timing: the fake clock does that.
func settle() { time.Sleep(20 * time.Millisecond) }

func next(t *testing.T, ch <-chan wire.WatchFrame) wire.WatchFrame {
	t.Helper()
	select {
	case f, ok := <-ch:
		if !ok {
			t.Fatal("the watch closed; want a frame")
		}
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no frame came")
	}
	return wire.WatchFrame{}
}

// queued is the frame waiting in ch, without waiting for one.
func queued(t *testing.T, ch <-chan wire.WatchFrame) wire.WatchFrame {
	t.Helper()
	select {
	case f, ok := <-ch:
		if !ok {
			t.Fatal("the watch closed; want a frame queued")
		}
		return f
	default:
		t.Fatal("no frame queued")
	}
	return wire.WatchFrame{}
}

func closes(t *testing.T, ch <-chan wire.WatchFrame) {
	t.Helper()
	select {
	case f, ok := <-ch:
		if ok {
			t.Fatalf("got %+v; want the watch closed", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch never closed")
	}
}

func quiet(t *testing.T, ch <-chan wire.WatchFrame) {
	t.Helper()
	settle()
	select {
	case f, ok := <-ch:
		t.Fatalf("got %+v (open %v); want nothing", f, ok)
	default:
	}
}

func outcomes(ts []wire.Task) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID+":"+t.Outcome)
	}
	return out
}

func TestANewWatcherGetsASnapshotFromAFreshRead(t *testing.T) {
	r := start(t)
	r.reads.set(State{Tasks: []wire.Task{task("a", "one")}})
	w1, f := r.watchFresh(t.Context())
	if got := outcomes(f.Snapshot.Tasks); !slices.Equal(got, []string{"a:one"}) || f.Seq != 0 || f.Epoch != "e1" {
		t.Fatalf("first snapshot = %v seq %d epoch %q, want [a:one] seq 0 epoch e1", got, f.Seq, f.Epoch)
	}

	r.reads.set(State{Tasks: []wire.Task{task("a", "two")}})
	_, f2 := r.watchFresh(t.Context())

	if got := outcomes(f2.Snapshot.Tasks); !slices.Equal(got, []string{"a:two"}) {
		t.Errorf("second watcher's snapshot = %v, want [a:two]", got)
	}
	c := next(t, w1)
	if c.Change == nil || !slices.Equal(outcomes(c.Change.Tasks), []string{"a:two"}) {
		t.Errorf("first watcher's frame = %+v, want a change with a:two", c)
	}
	if c.Seq != 1 || f2.Seq != 1 {
		t.Errorf("change seq %d, snapshot seq %d; want 1 and 1", c.Seq, f2.Seq)
	}
	if n := r.reads.count(); n != 2 {
		t.Errorf("%d reads, want 2", n)
	}
}

func TestNothingChangedSendsNothing(t *testing.T) {
	r := start(t)
	r.reads.set(State{Tasks: []wire.Task{task("a", "one"), task("b", "")}})
	w, _ := r.watchFresh(t.Context())

	r.readAfterPoke() // the same rows
	quiet(t, w)

	r.reads.set(State{Tasks: []wire.Task{task("a", "two"), task("b", "")}})
	r.readAfterPoke()
	f := next(t, w)
	if f.Change == nil || f.Seq != 1 {
		t.Errorf("frame = %+v, want a change with seq 1: the read that found nothing kept seq 0", f)
	}
}

func TestAPokeWithNobodyWatchingReadsNothing(t *testing.T) {
	r := start(t)
	for range 5 {
		r.poke()
	}
	for range 100 {
		r.clock.advance(100 * time.Millisecond)
	}
	settle()
	if n := r.reads.count(); n != 0 {
		t.Errorf("%d reads with nobody watching, want 0", n)
	}
	if n := r.clock.count(); n != 0 {
		t.Errorf("%d timers armed with nobody watching, want 0", n)
	}

	// The first Watch starts the next read.
	w := r.watch(t.Context())
	r.reads.waitRead(t, 1)
	if f := next(t, w); f.Snapshot == nil {
		t.Errorf("first frame = %+v, want a snapshot", f)
	}
}

func TestPokesInABurstReadOnce(t *testing.T) {
	r := start(t, func(o *Options) { o.Every = 0 })
	r.watchFresh(t.Context())
	r.clock.advance(time.Second)
	at := r.clock.Now()

	r.poke()
	r.clock.waitArmed(t, at.Add(delay))
	for range 4 {
		r.clock.advance(20 * time.Millisecond)
		r.poke()
	}
	r.clock.advance(19 * time.Millisecond) // 99 ms after the first poke
	settle()
	if n := r.reads.count(); n != 1 {
		t.Fatalf("%d reads 99 ms after the first poke, want only the snapshot's", n)
	}
	r.clock.advance(time.Millisecond)
	r.reads.waitRead(t, 2)
	r.clock.advance(time.Second)
	settle()

	ts := r.reads.times()
	if len(ts) != 2 {
		t.Fatalf("%d reads after the burst, want 1", len(ts)-1)
	}
	if !ts[1].Equal(at.Add(delay)) {
		t.Errorf("the burst's read began at +%v, want +%v", ts[1].Sub(at), delay)
	}
}

func TestReadsStartAtLeastAQuarterSecondApart(t *testing.T) {
	t.Run("pokes every 10 ms", func(t *testing.T) {
		r := start(t, func(o *Options) { o.Every = 0 })
		r.watchFresh(t.Context())
		r.clock.advance(time.Second)
		from := r.clock.Now()

		want := 1
		for range 100 {
			r.poke()
			if r.clock.advance(10*time.Millisecond) > 0 {
				want++
				r.reads.waitRead(t, want)
			}
		}

		var in []time.Time
		for _, at := range r.reads.times() {
			if !at.Before(from) && at.Before(from.Add(time.Second)) {
				in = append(in, at)
			}
		}
		if len(in) == 0 || len(in) > 4 {
			t.Errorf("%d reads in the second of pokes, want 1 to 4", len(in))
		}
		for i := 1; i < len(in); i++ {
			if d := in[i].Sub(in[i-1]); d < gap {
				t.Errorf("reads %d and %d began %v apart, want at least %v", i-1, i, d, gap)
			}
		}
	})

	t.Run("a poke during a read", func(t *testing.T) {
		r := start(t, func(o *Options) { o.Every = 0 })
		r.gate(false)
		w := r.watch(t.Context())
		r.reads.waitRead(t, 1)
		r.reads.release(t)
		next(t, w)
		r.clock.advance(time.Second)
		at := r.clock.Now()

		r.poke()
		r.clock.waitArmed(t, at.Add(delay))
		r.clock.advance(delay)
		r.reads.waitRead(t, 2) // in flight until released
		r.poke()
		r.poke()
		r.reads.release(t)

		// One more, Gap after the read in flight began.
		r.clock.waitArmed(t, at.Add(delay+gap))
		r.clock.advance(gap)
		r.reads.waitRead(t, 3)
		r.reads.set(State{Tasks: []wire.Task{task("a", "")}})
		r.reads.release(t)
		next(t, w)
		if p := r.clock.pending(); len(p) != 0 {
			t.Errorf("timers armed after the read that followed: %v, want none", p)
		}
		r.clock.advance(time.Second)
		settle()
		if n := r.reads.count(); n != 3 {
			t.Errorf("%d reads, want 3: the snapshot's, the poke's, and one after it", n)
		}
	})
}

func TestTheTimerReadsOnlyWhileWatched(t *testing.T) {
	t.Run("nobody watching", func(t *testing.T) {
		r := start(t)
		for range 100 {
			r.clock.advance(100 * time.Millisecond)
		}
		settle()
		if n := r.reads.count(); n != 0 {
			t.Errorf("%d reads in 10 s with nobody watching, want 0", n)
		}
	})

	t.Run("one watcher", func(t *testing.T) {
		r := start(t)
		ctx, cancel := context.WithCancel(t.Context())
		w, _ := r.watchFresh(ctx)
		for k := 1; k <= 3; k++ {
			r.clock.waitArmed(t, t0.Add(time.Duration(k)*every))
			r.clock.advance(every)
			r.reads.waitRead(t, 1+k)
		}
		for i, at := range r.reads.times() {
			if want := t0.Add(time.Duration(i) * every); !at.Equal(want) {
				t.Errorf("read %d began at +%v, want +%v", i, at.Sub(t0), want.Sub(t0))
			}
		}

		cancel()
		closes(t, w)
		for range 100 {
			r.clock.advance(100 * time.Millisecond)
		}
		settle()
		if n := r.reads.count(); n != 4 {
			t.Errorf("%d reads after the watcher left, want still 4", n)
		}
	})

	t.Run("Every 0", func(t *testing.T) {
		r := start(t, func(o *Options) { o.Every = 0 })
		r.watchFresh(t.Context())
		for range 100 {
			r.clock.advance(100 * time.Millisecond)
		}
		settle()
		if n := r.reads.count(); n != 1 {
			t.Errorf("%d reads in 10 s with Every 0, want only the snapshot's", n)
		}
	})
}

func TestSeqCountsChangesAcrossWatchers(t *testing.T) {
	r := start(t)
	r.reads.set(State{Tasks: []wire.Task{task("a", "1")}})
	w1, f := r.watchFresh(t.Context())
	if f.Seq != 0 {
		t.Fatalf("first snapshot's seq = %d, want 0", f.Seq)
	}

	r.reads.set(State{Tasks: []wire.Task{task("a", "2")}})
	r.readAfterPoke()
	if f := next(t, w1); f.Change == nil || f.Seq != 1 {
		t.Fatalf("frame = %+v, want a change with seq 1", f)
	}

	w2, f2 := r.watchFresh(t.Context())
	if f2.Seq != 1 {
		t.Errorf("second snapshot's seq = %d, want 1: the last change it includes", f2.Seq)
	}

	r.reads.set(State{Tasks: []wire.Task{task("a", "3")}})
	r.readAfterPoke()
	for i, w := range []<-chan wire.WatchFrame{w1, w2} {
		if f := next(t, w); f.Change == nil || f.Seq != 2 {
			t.Errorf("watcher %d's frame = %+v, want a change with seq 2", i+1, f)
		}
	}
}

func TestASlowWatcherIsToldToStartOver(t *testing.T) {
	r := start(t, func(o *Options) { o.Queue = 2 })
	r.reads.set(State{Tasks: []wire.Task{task("a", "0")}})
	fast, _ := r.watchFresh(t.Context())
	r.clock.advance(gap)
	slow := r.watch(t.Context()) // never read: its snapshot stays queued
	r.reads.waitRead(t, 2)

	for i := 1; i <= 3; i++ {
		r.reads.set(State{Tasks: []wire.Task{task("a", fmt.Sprint(i))}})
		r.readAfterPoke()
		if f := next(t, fast); f.Change == nil || f.Seq != uint64(i) {
			t.Fatalf("fast watcher's frame = %+v, want change %d", f, i)
		}
	}

	f := next(t, slow)
	if f.StartOver != "fell behind" || f.Epoch != "e1" {
		t.Errorf("slow watcher's frame = %+v, want start over: fell behind", f)
	}
	closes(t, slow)
}

func TestStopTellsEveryWatcher(t *testing.T) {
	r := start(t)
	w1, _ := r.watchFresh(t.Context())
	w2, _ := r.watchFresh(t.Context())

	r.hub.Stop("wispd restarts")

	for i, w := range []<-chan wire.WatchFrame{w1, w2} {
		if f := queued(t, w); f.Stopping != "wispd restarts" || f.Epoch != "e1" {
			t.Errorf("watcher %d's frame = %+v, want stopping: wispd restarts", i+1, f)
		}
		closes(t, w)
	}

	late := r.hub.Watch(t.Context())
	if f := next(t, late); f.Stopping != "wispd restarts" {
		t.Errorf("a Watch after Stop got %+v, want stopping: wispd restarts", f)
	}
	closes(t, late)
}

func TestStopThenTheContextEndingStillSaysStopping(t *testing.T) {
	r := start(t)
	w, _ := r.watchFresh(r.ctx)

	r.hub.Stop("the executable changed")
	r.cancel()
	<-r.ran

	if f := next(t, w); f.Stopping != "the executable changed" {
		t.Errorf("frame = %+v, want stopping: the executable changed", f)
	}
	closes(t, w)
}

func TestStopAfterRunReturnedReturns(t *testing.T) {
	r := start(t)
	w, _ := r.watchFresh(r.ctx)
	r.cancel()
	<-r.ran

	done := make(chan struct{})
	go func() {
		r.hub.Stop("late")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop after Run returned never returned")
	}

	if f := next(t, w); f.Stopping != "wispd stopped" {
		t.Errorf("frame = %+v, want stopping: wispd stopped", f)
	}
	closes(t, w)
	late := r.hub.Watch(t.Context())
	if f := next(t, late); f.Stopping != "wispd stopped" {
		t.Errorf("a Watch after Run returned got %+v, want stopping: wispd stopped", f)
	}
	closes(t, late)
}

func TestRunsContextEndingSaysStopping(t *testing.T) {
	r := start(t)
	child, _ := r.watchFresh(r.ctx)                // ends with the hub's ctx
	other, _ := r.watchFresh(context.Background()) // doesn't

	r.cancel()

	for i, w := range []<-chan wire.WatchFrame{child, other} {
		if f := next(t, w); f.Stopping != "wispd stopped" {
			t.Errorf("watcher %d's frame = %+v, want stopping: wispd stopped", i+1, f)
		}
		closes(t, w)
	}
	<-r.ran
}

func TestRunWaitsForItsRead(t *testing.T) {
	r := start(t)
	r.gate(true)
	w := r.watch(r.ctx)
	r.reads.waitRead(t, 1)

	r.cancel()
	if f := next(t, w); f.Stopping != "wispd stopped" {
		t.Errorf("frame = %+v, want stopping: wispd stopped", f)
	}
	closes(t, w)
	settle()
	select {
	case <-r.ran:
		t.Fatal("Run returned while its read was in flight")
	default:
	}

	r.reads.release(t)
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return once its read did")
	}
}

// A read that never returns, as one stuck on a hung tmux, holds Run's end
// for StopWait at most. As wispd stops: Stop gives the watchers their
// stopping frames at once, then the ctx ends, and Run logs that it stops
// without the read and returns.
func TestRunStopsWithoutAReadThatNeverReturns(t *testing.T) {
	const stopWait = time.Second
	r := start(t, func(o *Options) { o.StopWait = stopWait })
	r.gate(true)
	t.Cleanup(func() { close(r.reads.gate) }) // after Run has returned
	w := r.watch(t.Context())
	r.reads.waitRead(t, 1)

	r.hub.Stop("wispd restarts")
	if f := queued(t, w); f.Stopping != "wispd restarts" {
		t.Errorf("frame = %+v, want stopping: wispd restarts", f)
	}
	closes(t, w)
	r.cancel()
	limit := r.clock.Now().Add(stopWait)
	r.clock.waitArmed(t, limit)
	r.clock.advance(stopWait - time.Millisecond)
	settle()
	select {
	case <-r.ran:
		t.Fatal("Run returned before StopWait passed")
	default:
	}

	r.clock.advance(time.Millisecond)
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return once StopWait passed")
	}
	want := "watch: the read in flight didn't return within 1s; stopping without it"
	if got := r.logs.all(); !slices.Equal(got, []string{want}) {
		t.Errorf("logs = %q, want %q", got, want)
	}
}

// With no StopWait set, Run's end waits 2 s for the read in flight.
func TestStopWaitIsTwoSecondsByDefault(t *testing.T) {
	r := start(t, func(o *Options) { o.Every = 0 }) // no timer of its own at 2 s
	r.gate(true)
	t.Cleanup(func() { close(r.reads.gate) })
	r.watch(t.Context())
	r.reads.waitRead(t, 1)
	r.cancel()
	r.clock.waitArmed(t, r.clock.Now().Add(2*time.Second))
	r.clock.advance(2 * time.Second)
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return 2 s after its ctx ended")
	}
}

func TestAFailedReadKeepsTheRowsAndClearsWhenOneSucceeds(t *testing.T) {
	r := start(t)
	r.reads.set(State{Tasks: []wire.Task{task("a", ""), task("b", "")}})
	w, _ := r.watchFresh(t.Context())

	r.reads.fail(errors.New("tmux: no server"))
	r.readAfterPoke()
	f := next(t, w)
	if f.Change == nil || f.Change.Error == nil || *f.Change.Error != "tmux: no server" {
		t.Fatalf("frame = %+v, want a change with the error", f)
	}
	if c := f.Change; len(c.Tasks) != 0 || len(c.Gone) != 0 || !slices.Equal(c.Order, []string{"a", "b"}) || c.Config != nil {
		t.Errorf("change = %+v, want no rows, nothing gone, order [a b]", c)
	}

	r.readAfterPoke() // the same error
	quiet(t, w)

	r.reads.fail(nil)
	r.readAfterPoke()
	f = next(t, w)
	if f.Change == nil || f.Change.Error == nil || *f.Change.Error != "" || f.Seq != 2 {
		t.Fatalf("frame = %+v, want change 2 clearing the error", f)
	}
	if len(f.Change.Tasks) != 0 {
		t.Errorf("rows %v, want none: they didn't change", ids(f.Change.Tasks))
	}
	if n := r.logs.count("watch: reading the tasks: tmux: no server"); n != 1 {
		t.Errorf("logged the error %d times, want once; logs: %q", n, r.logs.all())
	}
}

func TestAFirstReadThatFailsSendsTheError(t *testing.T) {
	r := start(t)
	r.reads.fail(errors.New("tmux: no server"))
	_, f := r.watchFresh(t.Context())
	if f.Snapshot.Error != "tmux: no server" || len(f.Snapshot.Tasks) != 0 {
		t.Errorf("snapshot = %+v, want the error and no rows", f.Snapshot)
	}
}

func TestAConfigErrorIsPartOfTheState(t *testing.T) {
	r := start(t)
	r.reads.set(State{Tasks: []wire.Task{task("a", "")}})
	w, _ := r.watchFresh(t.Context())

	bad := "line 3: expected '=' after a key"
	r.reads.set(State{Tasks: []wire.Task{task("a", "")}, Config: bad})
	r.readAfterPoke()
	f := next(t, w)
	if f.Change == nil || f.Change.Config == nil || *f.Change.Config != bad {
		t.Fatalf("frame = %+v, want a change with the config's error", f)
	}
	if c := f.Change; len(c.Tasks) != 0 || c.Error != nil || !slices.Equal(c.Order, []string{"a"}) {
		t.Errorf("change = %+v, want no rows, no read error, order [a]", c)
	}

	r.reads.set(State{Tasks: []wire.Task{task("a", "")}})
	r.readAfterPoke()
	f = next(t, w)
	if f.Change == nil || f.Change.Config == nil || *f.Change.Config != "" {
		t.Errorf("frame = %+v, want a change clearing the config's error", f)
	}
}

func TestAWatcherLeavingStopsItsFramesOnly(t *testing.T) {
	r := start(t)
	ctx, cancel := context.WithCancel(t.Context())
	leaving, _ := r.watchFresh(ctx)
	staying, _ := r.watchFresh(t.Context())

	cancel()
	closes(t, leaving)

	r.reads.set(State{Tasks: []wire.Task{task("a", "")}})
	r.readAfterPoke()
	if f := next(t, staying); f.Change == nil || f.Seq != 1 {
		t.Errorf("frame = %+v, want change 1", f)
	}
}

func TestASlowReadIsLoggedAtMostOnceAMinute(t *testing.T) {
	r := start(t, func(o *Options) { o.Every = 0 })
	r.gate(false)
	const slow = "watch: reading the tasks took "

	w := r.watch(t.Context())
	r.reads.waitRead(t, 1)
	r.clock.advance(600 * time.Millisecond)
	r.reads.release(t)
	next(t, w)
	if got := r.logs.all(); !slices.Equal(got, []string{slow + "600ms"}) {
		t.Fatalf("logs = %q, want one slow read", got)
	}

	read := func(outcome string) {
		r.reads.set(State{Tasks: []wire.Task{task("a", outcome)}})
		r.readAfterPoke()
		r.clock.advance(600 * time.Millisecond)
		r.reads.release(t)
		next(t, w)
	}
	read("1")
	if n := r.logs.count(slow); n != 1 {
		t.Errorf("logged %d slow reads within a minute, want 1", n)
	}
	r.clock.advance(time.Minute)
	read("2")
	if n := r.logs.count(slow); n != 2 {
		t.Errorf("logged %d slow reads a minute apart, want 2", n)
	}

	// A quick read logs nothing.
	r.gate(false)
	r.reads.set(State{Tasks: []wire.Task{task("a", "3")}})
	r.readAfterPoke()
	r.reads.release(t)
	next(t, w)
	if n := len(r.logs.all()); n != 2 {
		t.Errorf("logs = %q, want the two slow reads only", r.logs.all())
	}
}

func TestPokeAndWatchBeforeRunNeverBlock(t *testing.T) {
	clock := newFakeClock(t0)
	rd := &reads{clock: clock, began: make(chan int, 10)}
	h := New(Options{Epoch: "e1", Read: rd.read, Clock: clock, Delay: delay, Gap: gap, Queue: 64})

	done := make(chan struct{})
	var w <-chan wire.WatchFrame
	go func() {
		h.Poke()
		h.Poke()
		w = h.Watch(t.Context())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Poke or Watch blocked before Run")
	}

	ctx, cancel := context.WithCancel(t.Context())
	ran := make(chan struct{})
	go func() {
		h.Run(ctx)
		close(ran)
	}()
	if f := next(t, w); f.Snapshot == nil {
		t.Errorf("first frame = %+v, want a snapshot", f)
	}
	cancel()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after its ctx ended")
	}
}

func TestStopBeforeRunStopsTheWatchers(t *testing.T) {
	clock := newFakeClock(t0)
	rd := &reads{clock: clock, began: make(chan int, 10)}
	h := New(Options{Epoch: "e1", Read: rd.read, Clock: clock, Delay: delay, Gap: gap, Queue: 64})
	ctx, cancel := context.WithCancel(t.Context())
	early := h.Watch(t.Context())
	gone := h.Watch(ctx)
	cancel() // a watcher whose ctx ends before Run starts

	h.Stop("wispd restarts")

	for i, w := range []<-chan wire.WatchFrame{early, gone} {
		if f := queued(t, w); f.Stopping != "wispd restarts" || f.Seq != 0 || f.Epoch != "e1" {
			t.Errorf("watcher %d's frame = %+v, want stopping: wispd restarts, seq 0", i+1, f)
		}
		closes(t, w)
	}

	runCtx, stop := context.WithCancel(t.Context())
	ran := make(chan struct{})
	go func() {
		h.Run(runCtx)
		close(ran)
	}()
	late := h.Watch(t.Context())
	if f := next(t, late); f.Stopping != "wispd restarts" {
		t.Errorf("a Watch after Stop got %+v, want stopping: wispd restarts", f)
	}
	closes(t, late)
	h.Poke()
	settle()
	if n := rd.count(); n != 0 {
		t.Errorf("%d reads after Stop, want 0", n)
	}
	stop()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after its ctx ended")
	}
}

func TestAWatchWhoseContextHasEndedCloses(t *testing.T) {
	r := start(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	var chans []<-chan wire.WatchFrame
	for range 50 {
		chans = append(chans, r.hub.Watch(ended))
	}
	for _, ch := range chans {
		// It may get a snapshot before it closes, never anything else.
		for f := range ch {
			if f.Snapshot == nil {
				t.Fatalf("frame = %+v, want at most a snapshot", f)
			}
		}
	}

	// Those watchers may have begun a read before they left, and its fake
	// Read may not have recorded its start yet, so watchFresh can't tell
	// whether Gap holds the next read back. Moving the clock Gap on makes
	// the next read due at once either way: every watcher above has left,
	// so no read can begin later than now.
	r.clock.advance(gap)
	if f := next(t, r.watch(t.Context())); f.Snapshot == nil {
		t.Errorf("first frame = %+v, want a snapshot", f)
	}
}

func TestAWatchRacingAStopNeverPanics(t *testing.T) {
	r := start(t)
	w, _ := r.watchFresh(t.Context())
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	var wg sync.WaitGroup
	chans := make(chan (<-chan wire.WatchFrame), 200)
	for range 100 {
		wg.Go(func() { chans <- r.hub.Watch(ended) })
		wg.Go(func() { chans <- r.hub.Watch(t.Context()) })
	}
	r.hub.Stop("wispd restarts")
	wg.Wait()
	close(chans)

	for ch := range chans {
		for f := range ch { // every one closes
			if f.Change != nil || f.StartOver != "" {
				t.Fatalf("frame = %+v, want only a snapshot or the stopping frame", f)
			}
		}
	}
	if f := next(t, w); f.Stopping != "wispd restarts" {
		t.Errorf("frame = %+v, want stopping: wispd restarts", f)
	}
	closes(t, w)
}

func TestAReadCutShortByShutdownSendsNoError(t *testing.T) {
	// Run's ctx ending and its read returning are both ready when Run
	// next chooses; select picks either, so try enough times for both.
	for i := range 20 {
		r := start(t, func(o *Options) { o.Every = 0 })
		r.reads.set(State{Tasks: []wire.Task{task("a", "")}})
		w, _ := r.watchFresh(t.Context())
		r.gate(false)
		r.readAfterPoke() // in flight until the ctx ends

		release := r.clock.holdNow()
		r.poke() // Run waits in Now while handling it
		r.cancel()
		for deadline := time.Now().Add(5 * time.Second); len(r.hub.reads) == 0; {
			if time.Now().After(deadline) {
				t.Fatal("the read never returned")
			}
			time.Sleep(time.Millisecond)
		}
		release()

		if f := next(t, w); f.Stopping != "wispd stopped" {
			t.Fatalf("try %d: frame = %+v, want stopping: wispd stopped", i, f)
		}
		closes(t, w)
		<-r.ran
		if got := r.logs.all(); len(got) != 0 {
			t.Fatalf("try %d: logs = %q, want none", i, got)
		}
	}
}

// A poke during a new watcher's first read asks for one more read after
// it, as any poke during a read does: what changed after that read began
// still reaches the watcher, as a change.
func TestAPokeDuringTheFirstReadReadsAgain(t *testing.T) {
	r := start(t, func(o *Options) { o.Every = 0 })
	r.gate(false)
	r.reads.set(State{Tasks: []wire.Task{task("a", "one")}})
	ch := r.watch(t.Context())
	r.reads.waitRead(t, 1)
	began := r.reads.times()[0]
	r.poke() // a.two is written as the snapshot's read goes on
	r.reads.release(t)
	if f := next(t, ch); f.Snapshot == nil || !slices.Equal(outcomes(f.Snapshot.Tasks), []string{"a:one"}) {
		t.Fatalf("first frame = %+v, want the snapshot with a:one", f)
	}
	r.reads.set(State{Tasks: []wire.Task{task("a", "two")}})
	r.clock.waitArmed(t, began.Add(gap))
	r.clock.advance(began.Add(gap).Sub(r.clock.Now()))
	r.reads.waitRead(t, 2)
	r.reads.release(t)
	if c := next(t, ch); c.Change == nil || !slices.Equal(outcomes(c.Change.Tasks), []string{"a:two"}) || c.Seq != 1 {
		t.Errorf("after the poke = %+v, want a change with a:two, seq 1", c)
	}
}
