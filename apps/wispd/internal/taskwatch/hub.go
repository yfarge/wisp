package taskwatch

import (
	"context"
	"slices"
	"sync"
	"time"

	"wisp/lib/wire"
)

// State is what a read found: every task's row in Assemble's order and
// the config's error. The hub sets Error itself when Read fails.
type State = wire.WatchState

// Clock is the time the hub reads by and waits on. Tests use a fake one.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Options are a hub's reader, clock and periods.
type Options struct {
	Epoch string                                   // new each time wispd starts
	Read  func(ctx context.Context) (State, error) // every task's row
	Clock Clock                                    // the real one when nil
	Delay time.Duration                            // 100 ms: first poke to its read (0 means 100 ms)
	Gap   time.Duration                            // 250 ms: least time between two reads' starts (0 means 250 ms)
	Every time.Duration                            // 2 s: a read while anyone watches; 0 for none
	Queue int                                      // 64 frames a watcher (0 means 64)
	// StopWait is how long Run, once its ctx ends, waits for the read in
	// flight (0 means 2 s).
	StopWait time.Duration
	Logf     func(format string, args ...any) // nil logs nothing
}

const (
	defaultDelay = 100 * time.Millisecond
	defaultGap   = 250 * time.Millisecond
	defaultQueue = 64
	// defaultStopWait keeps wispd's stop well inside its server's 5 s
	// grace, and launchd's patience.
	defaultStopWait = 2 * time.Second
	// slowRead is how long a read takes before the hub logs it, at most
	// once every slowLogEvery.
	slowRead     = 500 * time.Millisecond
	slowLogEvery = time.Minute
	// stopped is the stopping frame's why when Run's ctx ends without a
	// Stop.
	stopped = "wispd stopped"
	// fellBehind is the start-over frame's why for a full queue.
	fellBehind = "fell behind"
)

// Hub reads every task's row when poked and sends each watcher what
// changed. Run's goroutine owns the rows, the seq and the timers; Watch,
// Poke and Stop reach it through channels, and never block on it before
// Run starts.
type Hub struct {
	o Options

	pokes   chan struct{}    // one waiting poke stands for many
	arrived chan struct{}    // the inbox has a watcher
	leaves  chan *watcher    // a watcher's ctx ended
	stops   chan stopRequest // Stop
	over    chan struct{}    // closed once Run has stopped every watcher
	reads   chan readResult  // Run's read in flight

	mu      sync.Mutex
	inbox   []*watcher // Watch calls Run hasn't taken
	started bool       // Run has begun
	ended   bool       // Run's ctx ended
	why     string     // set once stopping: a Watch then gets only that frame
	lastSeq uint64     // the seq the stopping frames carry
}

// watcher is one Watch. Until Run takes it from the inbox, only h.mu's
// holder touches it; after, only Run's goroutine does.
type watcher struct {
	ctx     context.Context
	out     chan wire.WatchFrame // Queue frames, and room for a last one
	release func() bool          // stops the ctx's AfterFunc; set by take
	closed  bool
}

type stopRequest struct {
	why  string
	done chan struct{}
}

type readResult struct {
	st  State
	err error
}

// New makes a hub; Run starts it.
func New(o Options) *Hub {
	if o.Clock == nil {
		o.Clock = realClock{}
	}
	if o.Delay <= 0 {
		o.Delay = defaultDelay
	}
	if o.Gap <= 0 {
		o.Gap = defaultGap
	}
	if o.Queue <= 0 {
		o.Queue = defaultQueue
	}
	if o.StopWait <= 0 {
		o.StopWait = defaultStopWait
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	return &Hub{
		o:       o,
		pokes:   make(chan struct{}, 1),
		arrived: make(chan struct{}, 1),
		leaves:  make(chan *watcher),
		stops:   make(chan stopRequest),
		over:    make(chan struct{}),
		reads:   make(chan readResult, 1),
	}
}

// Epoch is the epoch every frame carries.
func (h *Hub) Epoch() string { return h.o.Epoch }

// Poke asks for a read soon: Delay after the first poke since the last
// read began, and at least Gap after that read began. Pokes meanwhile
// join it; a poke during a read asks for one more after it. With nobody
// watching, a poke reads nothing. It never blocks.
func (h *Hub) Poke() {
	select {
	case h.pokes <- struct{}{}:
	default:
	}
}

// Watch's first frame is a snapshot from a read begun after Watch was
// called; then changes. It closes after a start-over or stopping frame,
// or when ctx ends. It never blocks.
func (h *Hub) Watch(ctx context.Context) <-chan wire.WatchFrame {
	w := &watcher{ctx: ctx, out: make(chan wire.WatchFrame, h.o.Queue+1)}
	h.mu.Lock()
	if h.why != "" {
		h.final(w, h.stopping(h.why, h.lastSeq))
		h.mu.Unlock()
		return w.out
	}
	h.inbox = append(h.inbox, w)
	h.mu.Unlock()
	select {
	case h.arrived <- struct{}{}:
	default:
	}
	return w.out
}

// Stop sends each watcher a stopping frame; a later Watch gets only one.
// It returns once every frame is queued. After Run has returned it does
// nothing: Run sent the frames itself when its ctx ended.
func (h *Hub) Stop(why string) {
	h.mu.Lock()
	if h.ended || h.why != "" {
		h.mu.Unlock()
		return
	}
	if !h.started {
		h.why = why
		inbox := h.inbox
		h.inbox = nil
		for _, w := range inbox {
			h.final(w, h.stopping(why, 0))
		}
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	req := stopRequest{why: why, done: make(chan struct{})}
	select {
	case h.stops <- req:
		<-req.done
	case <-h.over:
	}
}

func (h *Hub) stopping(why string, seq uint64) wire.WatchFrame {
	return wire.WatchFrame{Epoch: h.o.Epoch, Seq: seq, Stopping: why}
}

// final queues f, the watcher's last frame, and closes its channel. The
// channel has room for it, and closing keeps what is queued.
func (h *Hub) final(w *watcher, f wire.WatchFrame) {
	if w.closed {
		return
	}
	w.out <- f
	w.drop()
}

// drop closes the watcher's channel, keeping what is queued.
func (w *watcher) drop() {
	if w.closed {
		return
	}
	w.closed = true
	close(w.out)
	if w.release != nil {
		w.release()
	}
}

// Run reads and sends until ctx ends. Then it sends every watcher a
// stopping frame, unless Stop did, and returns once its read in flight
// has returned, or StopWait has passed.
func (h *Hub) Run(ctx context.Context) {
	h.mu.Lock()
	h.started = true
	h.mu.Unlock()
	r := &run{h: h, ctx: ctx, o: h.o}
	for {
		r.take()
		r.arm()
		select {
		case <-ctx.Done():
			r.end()
			return
		case <-h.pokes:
			r.request(r.o.Clock.Now().Add(r.o.Delay))
		case <-h.arrived: // take, above, has them
		case w := <-h.leaves:
			r.leave(w)
		case req := <-h.stops:
			r.stop(req.why)
			close(req.done)
		case <-r.due:
			r.due = nil
			r.begin()
		case <-r.tick:
			r.tick = nil
			r.request(r.o.Clock.Now())
		case res := <-h.reads:
			r.finish(res)
		}
	}
}

// run is the state Run's goroutine owns.
type run struct {
	h   *Hub
	ctx context.Context
	o   Options

	waiting  []*watcher // asked for a snapshot; no read has begun since
	inflight []*watcher // get a snapshot from the read in flight
	active   []*watcher // had their snapshot; get changes

	have bool   // last holds a read
	last State  // the rows the active watchers have; kept while the hub lives (Decision 13)
	seq  uint64 // change frames sent this epoch

	reading   bool
	lastStart time.Time        // when the last read began
	next      time.Time        // when a read is wanted; zero for none
	due       <-chan time.Time // the next read's timer
	tick      <-chan time.Time // Every's timer

	errLogged  string    // the read error logged last; "" since a read succeeded
	slowLogged time.Time // when a slow read was logged last
}

func (r *run) watching() bool {
	return len(r.waiting)+len(r.inflight)+len(r.active) > 0
}

// take moves the watchers Watch queued into waiting, each asking for a
// read at once (no Delay; still Gap after the last). Only now does a
// watcher's ctx ending reach Run, so a watcher Run never took has no
// goroutine waiting to leave, and Run's goroutine alone sets release.
func (r *run) take() {
	r.h.mu.Lock()
	inbox := r.h.inbox
	r.h.inbox = nil
	for _, w := range inbox {
		w.release = context.AfterFunc(w.ctx, func() {
			select {
			case r.h.leaves <- w:
			case <-r.h.over:
			}
		})
	}
	r.h.mu.Unlock()
	if len(inbox) == 0 {
		return
	}
	r.waiting = append(r.waiting, inbox...)
	r.request(r.o.Clock.Now())
}

// request asks for a read at at, or sooner if one was asked for sooner.
// A read already armed takes it as it is.
func (r *run) request(at time.Time) {
	if !r.watching() || r.due != nil {
		return
	}
	if r.next.IsZero() || at.Before(r.next) {
		r.next = at
	}
}

// arm sets the timers: the wanted read's, no sooner than Gap after the
// last read began, and Every's while anyone watches.
func (r *run) arm() {
	if !r.watching() {
		r.next = time.Time{}
		r.tick = nil
		return
	}
	if !r.reading && r.due == nil && !r.next.IsZero() {
		at := r.next
		if g := r.lastStart.Add(r.o.Gap); g.After(at) {
			at = g
		}
		r.due = r.o.Clock.After(at.Sub(r.o.Clock.Now()))
	}
	if r.o.Every > 0 && r.tick == nil {
		r.tick = r.o.Clock.After(r.o.Every)
	}
}

// begin starts a read for the watchers waiting, if anyone watches.
func (r *run) begin() {
	r.next = time.Time{}
	if !r.watching() {
		return
	}
	r.reading = true
	r.lastStart = r.o.Clock.Now()
	r.inflight = append(r.inflight, r.waiting...)
	r.waiting = nil
	read, reads := r.o.Read, r.h.reads
	go func() {
		st, err := read(r.ctx)
		reads <- readResult{st: st, err: err}
	}()
}

// finish takes a read's result: a change to the active watchers when the
// rows, the order, the config or the error differ, and a snapshot to the
// watchers whose read it was.
func (r *run) finish(res readResult) {
	r.reading = false
	if r.ctx.Err() != nil {
		// The read was cut short by the hub's own end: it sends and logs
		// nothing, and end's stopping frames follow.
		return
	}
	now := r.o.Clock.Now()
	if d := now.Sub(r.lastStart); d > slowRead && (r.slowLogged.IsZero() || now.Sub(r.slowLogged) >= slowLogEvery) {
		r.o.Logf("watch: reading the tasks took %v", d.Round(time.Millisecond))
		r.slowLogged = now
	}

	st := res.st
	if res.err != nil {
		if msg := res.err.Error(); msg != r.errLogged {
			r.o.Logf("watch: reading the tasks: %v", res.err)
			r.errLogged = msg
		}
		// Decision 13: the last good rows stay, with the error. The hub
		// keeps them for as long as it lives, so a new watcher whose
		// first read fails gets them too.
		st = r.last
		st.Error = res.err.Error()
	} else {
		r.errLogged = ""
	}

	var change *wire.WatchChange
	if r.have && len(r.active) > 0 {
		change = diff(r.last, st)
	}
	r.last, r.have = st, true
	if change != nil {
		r.seq++
	}
	// The timers come before the frames, so a test that has a frame
	// knows the timers this read arms are armed. The watchers this read
	// is the snapshot of count as watching, so a poke during the read
	// still asks for the next.
	snapshot := r.inflight
	r.inflight = nil
	before := r.active
	r.active = slices.Concat(before, snapshot)
	r.arm()
	r.active = before
	if change != nil {
		r.sendAll(wire.WatchFrame{Epoch: r.o.Epoch, Seq: r.seq, Change: change})
	}
	for _, w := range snapshot {
		st := r.last
		if r.send(w, wire.WatchFrame{Epoch: r.o.Epoch, Seq: r.seq, Snapshot: &st}) {
			r.active = append(r.active, w)
		}
	}
}

// sendAll sends f to every active watcher, dropping those that fell
// behind.
func (r *run) sendAll(f wire.WatchFrame) {
	kept := r.active[:0]
	for _, w := range r.active {
		if r.send(w, f) {
			kept = append(kept, w)
		}
	}
	clear(r.active[len(kept):])
	r.active = kept
}

// send queues f for w, and says whether w still watches. A full queue is
// dropped for a start-over frame, and w gets nothing more (Decision 10).
func (r *run) send(w *watcher, f wire.WatchFrame) bool {
	if w.closed {
		return false
	}
	if len(w.out) < r.o.Queue {
		w.out <- f
		return true
	}
	for len(w.out) > 0 {
		select {
		case <-w.out:
		default:
		}
	}
	r.h.final(w, wire.WatchFrame{Epoch: r.o.Epoch, Seq: r.seq, StartOver: fellBehind})
	return false
}

// leave closes the channel of a watcher whose ctx ended. Once Run's own
// ctx has ended, the watcher is stopping, not leaving: end sends it the
// stopping frame.
func (r *run) leave(w *watcher) {
	if r.ctx.Err() != nil {
		return
	}
	r.waiting = without(r.waiting, w)
	r.inflight = without(r.inflight, w)
	r.active = without(r.active, w)
	w.drop()
}

func without(ws []*watcher, w *watcher) []*watcher {
	for i, x := range ws {
		if x == w {
			return append(ws[:i], ws[i+1:]...)
		}
	}
	return ws
}

// stop sends every watcher a stopping frame, once.
func (r *run) stop(why string) {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	if r.h.why != "" {
		return
	}
	r.stopAll(why)
}

// stopAll sets why and sends every watcher its stopping frame. It holds
// h.mu, so a Stop or a Watch that sees why finds the frames queued.
// Queuing never blocks: each channel keeps room for its last frame.
func (r *run) stopAll(why string) {
	r.h.why, r.h.lastSeq = why, r.seq
	f := r.h.stopping(why, r.seq)
	for _, ws := range [][]*watcher{r.h.inbox, r.waiting, r.inflight, r.active} {
		for _, w := range ws {
			r.h.final(w, f)
		}
	}
	r.h.inbox, r.waiting, r.inflight, r.active = nil, nil, nil, nil
}

// end stops every watcher, unless Stop did, then waits for the read in
// flight, for StopWait at most. A read still running then, such as one
// stuck on a hung tmux, is left to return into reads, which has room for
// it, and nobody takes its result.
func (r *run) end() {
	r.h.mu.Lock()
	r.h.ended = true
	if r.h.why == "" {
		r.stopAll(stopped)
	}
	r.h.mu.Unlock()
	close(r.h.over)
	if !r.reading {
		return
	}
	select {
	case <-r.h.reads:
	case <-r.o.Clock.After(r.o.StopWait):
		r.o.Logf("watch: the read in flight didn't return within %v; stopping without it", r.o.StopWait)
	}
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
