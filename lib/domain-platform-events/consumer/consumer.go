package consumer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"wisp/lib/domain-platform-events/consumer/internal/db"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

// Every is how often Run passes when nothing wakes it: it picks up what
// other processes write (the CLI's writes, until 7b-5).
const Every = time.Second

// batch is the most events a pass reads at once for one consumer.
const batch = 100

// Handler handles one event in tx, the BEGIN IMMEDIATE transaction that
// also moves the consumer's place, so its writes and its place commit or
// roll back together.
type Handler func(ctx context.Context, tx sqlite.Tx, e log.Envelope) error

// Deliverer does a consumer's work outside the store (a desktop note, say),
// with no transaction open. Its place moves after, in a short transaction
// of its own, so an event it was handed may be delivered again after a
// crash or an error: at least once.
type Deliverer func(ctx context.Context, e log.Envelope) error

// Consumer is one reader of the event log with its own place. It sets
// exactly one of Handle and Deliver. Either must be safe to see an event
// twice.
type Consumer struct {
	Name    string   // "status/notify", "desktop"
	Types   []string // the types it reads; others move its place without calling it
	Handle  Handler
	Deliver Deliverer
	// Timeout is how long one Deliver may take, DeliverTimeout when 0. One
	// that takes longer fails, and is tried again as any failure is; one
	// that never returns blocks neither the other consumers nor a stop.
	Timeout time.Duration
}

// DeliverTimeout is how long a Deliver may take when its consumer names
// no Timeout.
const DeliverTimeout = 10 * time.Second

// Failure is a consumer whose last try failed: since when, and its latest
// error.
type Failure struct {
	Consumer string
	Since    time.Time
	Error    string
}

// Dispatcher hands each consumer the events after its place, in seq order,
// one event per transaction. A consumer that fails is retried after 1 s,
// 5 s, then every 30 s, and blocks only itself. Each new error is logged
// once.
type Dispatcher struct {
	st     *sqlite.Store
	cs     []*state
	now    func() time.Time
	logf   func(string, ...any)
	wake   chan struct{}
	passMu sync.Mutex // one pass, or PlaceNew, at a time
	after  func()     // called after a pass that handled an event; nil for none

	mu sync.Mutex // guards each state's failure, which Failing reads
}

// state is one consumer as the dispatcher runs it.
type state struct {
	c      Consumer
	reads  map[string]bool
	placed bool
	seq    int64 // its place: the last event it has passed

	// Its failure, under Dispatcher.mu.
	failing bool
	since   time.Time
	err     string
	tries   int       // failures in a row
	retryAt time.Time // not tried again before then
	logged  string    // the error last logged
}

// NewDispatcher runs cs over st's event log, by now's clock (time.Now when
// nil), logging with logf (nothing when nil). A consumer with no name, a
// name twice, no types, or not exactly one of Handle and Deliver is a
// mistake in the program, and panics.
func NewDispatcher(st *sqlite.Store, cs []Consumer, now func() time.Time, logf func(string, ...any)) *Dispatcher {
	if now == nil {
		now = time.Now
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	d := &Dispatcher{st: st, now: now, logf: logf, wake: make(chan struct{}, 1)}
	names := map[string]bool{}
	for _, c := range cs {
		switch {
		case c.Name == "":
			panic("consumer: a consumer needs a name")
		case names[c.Name]:
			panic(fmt.Sprintf("consumer: %s is named twice", c.Name))
		case len(c.Types) == 0:
			panic(fmt.Sprintf("consumer: %s reads no types", c.Name))
		case (c.Handle == nil) == (c.Deliver == nil):
			panic(fmt.Sprintf("consumer: %s needs exactly one of Handle and Deliver", c.Name))
		}
		names[c.Name] = true
		s := &state{c: c, reads: map[string]bool{}}
		for _, t := range c.Types {
			s.reads[t] = true
		}
		d.cs = append(d.cs, s)
	}
	return d
}

// PlaceNew gives each consumer seen for the first time a place at the end
// of the log, and reads every consumer's place and stored failure. wispd
// calls it before its first drain, so the events that drain writes are
// handed on. A pass calls it too for any consumer it couldn't place.
func (d *Dispatcher) PlaceNew() error {
	d.passMu.Lock()
	defer d.passMu.Unlock()
	var errs []error
	for _, s := range d.cs {
		if err := d.place(s); err != nil {
			errs = append(errs, fmt.Errorf("place consumer %s: %w", s.c.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Wake asks for a pass soon; wispd calls it after each of its commits.
func (d *Dispatcher) Wake() {
	select {
	case d.wake <- struct{}{}:
	default: // a pass is asked for already
	}
}

// AfterHandled sets f, called after a pass in which any consumer handled
// an event (wispd pokes its task watch with it). Set it before Run.
func (d *Dispatcher) AfterHandled(f func()) { d.after = f }

// Run passes every 1 s and on Wake until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) { d.RunEvery(ctx, Every) }

// RunEvery is Run passing every every, or only on Wake when every is 0 or
// less (tests, through wispd's WISP_TEST_CHORES=manual). It passes once at
// the start.
func (d *Dispatcher) RunEvery(ctx context.Context, every time.Duration) {
	var tick <-chan time.Time
	if every > 0 {
		t := time.NewTicker(every)
		defer t.Stop()
		tick = t.C
	}
	for {
		d.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-d.wake:
		}
	}
}

// Failing lists consumers whose last pass failed, for wisp doctor, by name.
func (d *Dispatcher) Failing() []Failure {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Failure
	for _, s := range d.cs {
		if s.failing {
			out = append(out, Failure{Consumer: s.c.Name, Since: s.since, Error: s.err})
		}
	}
	slices.SortFunc(out, func(a, b Failure) int { return strings.Compare(a.Consumer, b.Consumer) })
	return out
}

// Pass hands each consumer the events past its place now, as a timed
// pass does.
func (d *Dispatcher) Pass(ctx context.Context) { d.pass(ctx) }

// pass hands each consumer that isn't waiting to retry the events past its
// place, then calls AfterHandled's f if any consumer handled one.
func (d *Dispatcher) pass(ctx context.Context) {
	if d.handOut(ctx) > 0 && d.after != nil {
		d.after()
	}
}

// handOut is pass's work, under passMu: it says how many events the
// consumers were handed.
func (d *Dispatcher) handOut(ctx context.Context) (handled int) {
	d.passMu.Lock()
	defer d.passMu.Unlock()
	for _, s := range d.cs {
		if ctx.Err() != nil {
			return handled
		}
		d.mu.Lock()
		wait := s.failing && d.now().Before(s.retryAt)
		d.mu.Unlock()
		if wait {
			continue
		}
		n, err := d.catchUp(ctx, s)
		handled += n
		switch {
		case ctx.Err() != nil: // stopping: not the consumer's failure
		case err != nil:
			d.fail(s, err)
		default:
			d.recovered(s)
		}
	}
	return handled
}

// catchUp hands s every event past its place, one transaction each, and
// stops at the first that fails. n is how many it handed s.
func (d *Dispatcher) catchUp(ctx context.Context, s *state) (n int, err error) {
	if !s.placed {
		if err := d.place(s); err != nil {
			return 0, fmt.Errorf("its place: %w", err)
		}
	}
	for {
		evs, err := log.After(d.st.DB, s.seq, batch)
		if err != nil {
			return n, fmt.Errorf("read the events after %d: %w", s.seq, err)
		}
		var passed *log.Envelope // the last event it doesn't read, not yet saved as its place
		for i := range evs {
			e := evs[i]
			if !s.reads[e.Type] {
				passed = &evs[i]
				continue
			}
			if err := d.hand(ctx, s, e); err != nil {
				return n, fmt.Errorf("event %d (%s): %w", e.Seq, e.Type, err)
			}
			n++
			s.seq, passed = e.Seq, nil
		}
		if passed != nil {
			if err := d.save(ctx, d.st.DB, s, *passed); err != nil {
				return n, fmt.Errorf("move past event %d: %w", passed.Seq, err)
			}
			s.seq = passed.Seq
		}
		if len(evs) < batch {
			return n, nil
		}
	}
}

// hand gives e to s and moves its place past e: in one transaction with
// Handle's writes, or after Deliver.
func (d *Dispatcher) hand(ctx context.Context, s *state, e log.Envelope) error {
	if s.c.Deliver != nil {
		if err := deliver(ctx, s.c, e); err != nil {
			return err
		}
		return d.save(ctx, d.st.DB, s, e)
	}
	tx, err := d.st.DB.BeginTx(ctx, nil) // BEGIN IMMEDIATE, from the store's settings
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // after Commit, a no-op
	if err := s.c.Handle(ctx, tx, e); err != nil {
		return err
	}
	if err := d.save(ctx, tx, s, e); err != nil {
		return err
	}
	return tx.Commit()
}

// deliverGrace is how long deliver waits, once a Deliver's context has
// ended, for it to stop and say how it went.
const deliverGrace = time.Second

// deliver runs c's Deliver on e within its timeout. A Deliver that stops
// when its context ends is taken at its word, within deliverGrace: a
// best-effort one may give up on an event and return nil. It doesn't wait
// longer for one that ignores its context: that one is left to finish on
// its own, and the event fails.
func deliver(ctx context.Context, c Consumer, e log.Envelope) error {
	limit := c.Timeout
	if limit <= 0 {
		limit = DeliverTimeout
	}
	dctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Deliver(dctx, e) }()
	select {
	case err := <-done:
		return err
	case <-dctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(deliverGrace):
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("delivering took longer than %s", limit)
}

// save stores s's place as e, in q. The caller moves s.seq once that
// commits.
func (d *Dispatcher) save(ctx context.Context, q db.DBTX, s *state, e log.Envelope) error {
	return db.New(q).SaveConsumerPlace(ctx, db.SaveConsumerPlaceParams{
		Consumer: s.c.Name, LastEventID: sqlite.NullText(string(e.ID)), LastSeq: e.Seq,
	})
}

// place gives s a place at the log's end unless it has one, and reads its
// place and any failure stored before this start.
func (d *Dispatcher) place(s *state) error {
	q := db.New(d.st.DB)
	ctx := context.Background()
	if err := q.PlaceConsumer(ctx, s.c.Name); err != nil {
		return err
	}
	row, err := q.ConsumerPlace(ctx, s.c.Name)
	if err != nil {
		return err
	}
	s.seq, s.placed = row.LastSeq, true
	d.mu.Lock()
	defer d.mu.Unlock()
	if row.FailingSince.Valid && !s.failing {
		// Failing before this start: tried again at once, and its next
		// error logged once more.
		s.failing, s.since, s.err, s.tries = true, sqlite.Time(row.FailingSince), sqlite.Text(row.Error), 0
	}
	return nil
}

// fail records s's failure: in memory for Failing, and in the store, which
// keeps when it began. It logs an error unlike the last one logged, and
// sets when to try again.
func (d *Dispatcher) fail(s *state, err error) {
	now := d.now()
	msg := err.Error()
	d.mu.Lock()
	if !s.failing {
		s.failing, s.since, s.tries = true, now, 0
	}
	s.tries++
	s.err, s.retryAt = msg, now.Add(retryAfter(s.tries))
	newErr := msg != s.logged
	s.logged = msg
	since := s.since
	d.mu.Unlock()
	if newErr {
		d.logf("consumer %s is failing: %s", s.c.Name, msg)
	}
	if err := db.New(d.st.DB).SaveConsumerFailure(context.Background(), db.SaveConsumerFailureParams{
		Consumer: s.c.Name, FailingSince: sqlite.NullTime(since), Error: sqlite.NullText(msg),
	}); err != nil {
		d.logf("record consumer %s's failure: %v", s.c.Name, err)
	}
}

// recovered clears s's failure after a pass that went through.
func (d *Dispatcher) recovered(s *state) {
	d.mu.Lock()
	was := s.failing
	s.failing, s.err, s.tries, s.logged, s.retryAt = false, "", 0, "", time.Time{}
	d.mu.Unlock()
	if !was {
		return
	}
	// Saving the place clears the stored failure, even when no event
	// moved it.
	q := db.New(d.st.DB)
	ctx := context.Background()
	row, err := q.ConsumerPlace(ctx, s.c.Name)
	if err == nil {
		err = q.SaveConsumerPlace(ctx, db.SaveConsumerPlaceParams{Consumer: s.c.Name, LastEventID: row.LastEventID, LastSeq: row.LastSeq})
	}
	if err != nil {
		d.logf("clear consumer %s's failure: %v", s.c.Name, err)
		return
	}
	d.logf("consumer %s is working again", s.c.Name)
}

// retryAfter is how long a consumer waits after its nth failure in a row:
// 1 s, 5 s, then 30 s.
func retryAfter(n int) time.Duration {
	switch n {
	case 1:
		return time.Second
	case 2:
		return 5 * time.Second
	}
	return 30 * time.Second
}

// Names are the dispatcher's consumers' names, in the order it was given
// them.
func (d *Dispatcher) Names() []string {
	out := make([]string, len(d.cs))
	for i, s := range d.cs {
		out[i] = s.c.Name
	}
	return out
}

// Passed is the place every named consumer that has one has passed: the
// lowest of their stored places. ok is false when none of them has a
// place, and then nothing holds the log back: a consumer placed later
// starts at the end.
func Passed(q sqlite.DBTX, names []string) (seq int64, ok bool, err error) {
	if len(names) == 0 {
		return 0, false, nil
	}
	row, err := db.New(q).LowestPlace(context.Background(), names)
	if err != nil {
		return 0, false, err
	}
	return row.Lowest, row.Placed > 0, nil
}
