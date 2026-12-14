package consumer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/domain-platform-events/consumer/internal/db"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

// The types only these tests write. Each is partitioned by its payload's key.
const (
	typeA     = "consumer-test.a"
	typeB     = "consumer-test.b"
	typeWrote = "consumer-test.wrote" // what a consumer writes as it handles an event
)

type payload struct {
	Key string `json:"key"`
}

func init() {
	for _, typ := range []string{typeA, typeB, typeWrote} {
		log.Register(typ, func(p json.RawMessage) string {
			var x payload
			_ = json.Unmarshal(p, &x)
			return x.Key
		})
	}
}

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// clock is a fake clock the tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// logs collects a dispatcher's log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

// count is how many lines contain s.
func (l *logs) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, s) {
			n++
		}
	}
	return n
}

func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// add appends an event of typ, keyed key, and gives its seq.
func add(t *testing.T, st *sqlite.Store, typ, key string) int64 {
	t.Helper()
	if _, err := log.Append(st.DB, typ, payload{Key: key}, log.Source{Kind: "user"}, t0); err != nil {
		t.Fatal(err)
	}
	var seq int64
	if err := st.DB.QueryRow(`SELECT MAX(seq) FROM event`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

// seen records the events a consumer handled, by seq.
type seen struct {
	mu   sync.Mutex
	seqs []int64
	keys []string
}

func (s *seen) handle(_ context.Context, _ sqlite.Tx, e log.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seqs = append(s.seqs, e.Seq)
	var p payload
	_ = json.Unmarshal(e.Payload, &p)
	s.keys = append(s.keys, p.Key)
	return nil
}

func (s *seen) got() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.seqs...)
}

// place is a consumer's stored place: its last_seq and last_event_id.
func place(t *testing.T, st *sqlite.Store, name string) (int64, string) {
	t.Helper()
	row, err := db.New(st.DB).ConsumerPlace(context.Background(), name)
	if err != nil {
		t.Fatalf("%s's place: %v", name, err)
	}
	return row.LastSeq, row.LastEventID.String
}

// stored is a consumer's stored failure: failing_since and error.
func stored(t *testing.T, st *sqlite.Store, name string) (sql.NullString, sql.NullString) {
	t.Helper()
	row, err := db.New(st.DB).ConsumerPlace(context.Background(), name)
	if err != nil {
		t.Fatalf("%s's row: %v", name, err)
	}
	return row.FailingSince, row.Error
}

func idOf(t *testing.T, st *sqlite.Store, seq int64) string {
	t.Helper()
	var id string
	if err := st.DB.QueryRow(`SELECT id FROM event WHERE seq = ?`, seq).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func newDispatcher(t *testing.T, st *sqlite.Store, c *clock, l *logs, cs ...Consumer) *Dispatcher {
	t.Helper()
	d := NewDispatcher(st, cs, c.now, l.logf)
	if err := d.PlaceNew(); err != nil {
		t.Fatal(err)
	}
	return d
}

// A consumer is handed each event of its types once, in seq order, and
// passes over the other types: its place moves past them without it being
// called.
func TestAConsumerSeesEachEventOnceInOrder(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	s := &seen{}
	d := newDispatcher(t, st, c, l, Consumer{Name: "watcher", Types: []string{typeA}, Handle: s.handle})

	a1 := add(t, st, typeA, "1")
	add(t, st, typeB, "2")
	a3 := add(t, st, typeA, "3")
	d.pass(context.Background())
	d.pass(context.Background())
	if got, want := s.got(), []int64{a1, a3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("handled %v, want %v once each", got, want)
	}

	b4 := add(t, st, typeB, "4")
	d.pass(context.Background())
	if got, want := s.got(), []int64{a1, a3}; !reflect.DeepEqual(got, want) {
		t.Errorf("handled %v after a type it doesn't read, want %v", got, want)
	}
	if seq, id := place(t, st, "watcher"); seq != b4 || id != idOf(t, st, b4) {
		t.Errorf("place = %d %s, want past the event it doesn't read: %d %s", seq, id, b4, idOf(t, st, b4))
	}

	a5 := add(t, st, typeA, "5")
	d.pass(context.Background())
	if got, want := s.got(), []int64{a1, a3, a5}; !reflect.DeepEqual(got, want) {
		t.Errorf("handled %v, want %v", got, want)
	}
	if seq, id := place(t, st, "watcher"); seq != a5 || id != idOf(t, st, a5) {
		t.Errorf("place = %d %s, want %d %s", seq, id, a5, idOf(t, st, a5))
	}
	if len(d.Failing()) != 0 {
		t.Errorf("Failing = %+v, want none", d.Failing())
	}
}

// More events than one read holds are all handled, in order.
func TestAConsumerReadsPastOneBatch(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	s := &seen{}
	d := newDispatcher(t, st, c, l, Consumer{Name: "watcher", Types: []string{typeA}, Handle: s.handle})
	var want []int64
	for i := range batch + 5 {
		want = append(want, add(t, st, typeA, fmt.Sprint(i)))
	}
	d.pass(context.Background())
	if got := s.got(); !reflect.DeepEqual(got, want) {
		t.Errorf("handled %d events, want %d in order", len(got), len(want))
	}
}

// One consumer failing holds only its own place: the others move on.
func TestAFailingConsumerBlocksOnlyItself(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	good := &seen{}
	d := newDispatcher(t, st, c, l,
		Consumer{Name: "broken", Types: []string{typeA}, Handle: func(context.Context, sqlite.Tx, log.Envelope) error {
			return errors.New("it broke")
		}},
		Consumer{Name: "good", Types: []string{typeA}, Handle: good.handle},
	)
	a1 := add(t, st, typeA, "1")
	a2 := add(t, st, typeA, "2")
	d.pass(context.Background())

	if got, want := good.got(), []int64{a1, a2}; !reflect.DeepEqual(got, want) {
		t.Errorf("the good consumer handled %v, want %v", got, want)
	}
	if seq, _ := place(t, st, "good"); seq != a2 {
		t.Errorf("good's place = %d, want %d", seq, a2)
	}
	if seq, _ := place(t, st, "broken"); seq != 0 {
		t.Errorf("broken's place = %d, want 0: it handled nothing", seq)
	}
	f := d.Failing()
	if len(f) != 1 || f[0].Consumer != "broken" || !f[0].Since.Equal(t0) || !strings.Contains(f[0].Error, "it broke") {
		t.Errorf("Failing = %+v, want broken since %v with its error", f, t0)
	}
	if since, msg := stored(t, st, "broken"); !since.Valid || sqlite.Time(since) != t0 || !strings.Contains(msg.String, "it broke") {
		t.Errorf("stored failure = %v %v, want since %v and the error", since, msg, t0)
	}
}

// A failing consumer is tried again 1 s after its first failure, 5 s after
// its second, then every 30 s, and logs each new error once. When it
// succeeds it moves on, and its failure is cleared.
func TestAFailingConsumerRetriesAndRecovers(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	var mu sync.Mutex
	var tries []time.Time
	errsLeft := []error{errors.New("boom"), errors.New("boom"), errors.New("bang"), nil}
	s := &seen{}
	d := newDispatcher(t, st, c, l, Consumer{Name: "flaky", Types: []string{typeA}, Handle: func(ctx context.Context, tx sqlite.Tx, e log.Envelope) error {
		mu.Lock()
		tries = append(tries, c.now())
		err := errsLeft[0]
		errsLeft = errsLeft[1:]
		mu.Unlock()
		if err != nil {
			return err
		}
		return s.handle(ctx, tx, e)
	}})
	a1 := add(t, st, typeA, "1")

	for _, at := range []time.Duration{
		0,                      // fails: boom
		999 * time.Millisecond, // too soon
		time.Second,            // fails again: boom
		6*time.Second - 1,      // too soon: 5 s after the second
		6 * time.Second,        // fails: bang
		36*time.Second - 1,     // too soon: 30 s after the third
	} {
		c.set(t0.Add(at))
		d.pass(context.Background())
		f := d.Failing()
		if len(f) != 1 || !f[0].Since.Equal(t0) {
			t.Fatalf("at +%v: Failing = %+v, want flaky since %v", at, f, t0)
		}
	}
	want := []time.Time{t0, t0.Add(time.Second), t0.Add(6 * time.Second)}
	if !reflect.DeepEqual(tries, want) {
		t.Errorf("tried at %v, want %v", tries, want)
	}
	if n := l.count("boom"); n != 1 {
		t.Errorf("logged boom %d times, want once", n)
	}
	if n := l.count("bang"); n != 1 {
		t.Errorf("logged bang %d times, want once", n)
	}
	if f := d.Failing(); !strings.Contains(f[0].Error, "bang") {
		t.Errorf("Failing's error = %q, want the latest, bang", f[0].Error)
	}

	c.set(t0.Add(36 * time.Second))
	d.pass(context.Background())
	if got := s.got(); !reflect.DeepEqual(got, []int64{a1}) {
		t.Fatalf("handled %v after it recovered, want [%d]", got, a1)
	}
	if f := d.Failing(); len(f) != 0 {
		t.Errorf("Failing = %+v after it recovered, want none", f)
	}
	if since, msg := stored(t, st, "flaky"); since.Valid || msg.Valid {
		t.Errorf("stored failure = %v %v after it recovered, want none", since, msg)
	}
	if seq, _ := place(t, st, "flaky"); seq != a1 {
		t.Errorf("place = %d, want %d", seq, a1)
	}

	// A new failure starts the waits again from 1 s, and logs again.
	errsLeft = []error{errors.New("boom"), nil}
	add(t, st, typeA, "2")
	c.set(t0.Add(time.Minute))
	d.pass(context.Background())
	c.set(t0.Add(time.Minute + time.Second))
	d.pass(context.Background())
	if n := l.count("boom"); n != 2 {
		t.Errorf("logged boom %d times, want again after recovering", n)
	}
	if len(d.Failing()) != 0 {
		t.Errorf("Failing = %+v, want none: the retry 1 s later succeeded", d.Failing())
	}
}

// A consumer's writes and its place commit together: when it fails, both
// roll back, so it sees the event again and its write isn't there twice.
func TestAConsumersPlaceMovesWithItsWrites(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	failOn := "2"
	d := newDispatcher(t, st, c, l, Consumer{Name: "writer", Types: []string{typeA}, Handle: func(_ context.Context, tx sqlite.Tx, e log.Envelope) error {
		var p payload
		_ = json.Unmarshal(e.Payload, &p)
		if _, err := log.Append(tx, typeWrote, payload{Key: p.Key}, log.Source{Kind: "wisp"}, t0); err != nil {
			return err
		}
		if p.Key == failOn {
			return errors.New("failed after writing")
		}
		return nil
	}})
	a1 := add(t, st, typeA, "1")
	add(t, st, typeA, "2")
	d.pass(context.Background())

	wrote := func() []string {
		rows, err := st.DB.Query(`SELECT json_extract(payload, '$.key') FROM event WHERE type = ? ORDER BY seq`, typeWrote)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var keys []string
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				t.Fatal(err)
			}
			keys = append(keys, k)
		}
		return keys
	}
	if got := wrote(); !reflect.DeepEqual(got, []string{"1"}) {
		t.Errorf("writes = %v, want only event 1's: event 2's rolled back", got)
	}
	if seq, _ := place(t, st, "writer"); seq != a1 {
		t.Errorf("place = %d, want %d: it stays before the event that failed", seq, a1)
	}

	failOn = ""
	c.set(t0.Add(time.Second))
	d.pass(context.Background())
	if got := wrote(); !reflect.DeepEqual(got, []string{"1", "2"}) {
		t.Errorf("writes = %v, want 1 then 2, each once", got)
	}
}

// A consumer first seen starts at the end of the log, so history isn't
// replayed into it. One with a place keeps it across a restart.
func TestANewConsumerStartsAtTheEnd(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	add(t, st, typeA, "old-1")
	old := add(t, st, typeA, "old-2")

	s := &seen{}
	d := newDispatcher(t, st, c, l, Consumer{Name: "late", Types: []string{typeA}, Handle: s.handle})
	if seq, id := place(t, st, "late"); seq != old || id != idOf(t, st, old) {
		t.Errorf("a new consumer's place = %d %s, want the log's end, %d %s", seq, id, old, idOf(t, st, old))
	}
	d.pass(context.Background())
	if got := s.got(); len(got) != 0 {
		t.Errorf("a new consumer handled %v, want none of the history", got)
	}

	// A restart: the consumer has a place, and events written while
	// wispd was down are handed to it.
	missed := add(t, st, typeA, "while-down")
	again := &seen{}
	d2 := newDispatcher(t, st, c, l, Consumer{Name: "late", Types: []string{typeA}, Handle: again.handle})
	d2.pass(context.Background())
	if got := again.got(); !reflect.DeepEqual(got, []int64{missed}) {
		t.Errorf("after a restart handled %v, want [%d]", got, missed)
	}

	// An empty log: the end is 0.
	empty := openStore(t)
	newDispatcher(t, empty, c, l, Consumer{Name: "first", Types: []string{typeA}, Handle: s.handle})
	if seq, id := place(t, empty, "first"); seq != 0 || id != "" {
		t.Errorf("place on an empty log = %d %q, want 0 and none", seq, id)
	}
}

// A consumer whose failure is stored before it has a place starts at the
// end of the log too, not at 0 (7b.15 review, M3).
func TestAConsumerThatFailsBeforeItHasAPlaceStartsAtTheEnd(t *testing.T) {
	st := openStore(t)
	add(t, st, typeA, "1")
	end := add(t, st, typeA, "2")
	err := db.New(st.DB).SaveConsumerFailure(context.Background(), db.SaveConsumerFailureParams{
		Consumer: "early", FailingSince: sqlite.NullTime(t0), Error: sqlite.NullText("no place yet"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if seq, id := place(t, st, "early"); seq != end || id != idOf(t, st, end) {
		t.Errorf("place = %d %s, want the log's end, %d", seq, id, end)
	}
	if since, msg := stored(t, st, "early"); sqlite.Time(since) != t0 || msg.String != "no place yet" {
		t.Errorf("failure = %v %v", since, msg)
	}
}

// A failure stored before a restart is still failing after it, with its
// first time, until the consumer succeeds.
func TestAStoredFailureIsFailingAfterARestart(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	broken := Consumer{Name: "broken", Types: []string{typeA}, Handle: func(context.Context, sqlite.Tx, log.Envelope) error {
		return errors.New("still broken")
	}}
	d := newDispatcher(t, st, c, l, broken)
	add(t, st, typeA, "1")
	d.pass(context.Background())

	c.set(t0.Add(time.Hour))
	d2 := newDispatcher(t, st, c, l, broken)
	if f := d2.Failing(); len(f) != 1 || !f[0].Since.Equal(t0) || !strings.Contains(f[0].Error, "still broken") {
		t.Errorf("after a restart Failing = %+v, want broken since %v", f, t0)
	}
	d2.pass(context.Background()) // tried at once after a restart
	if f := d2.Failing(); len(f) != 1 || !f[0].Since.Equal(t0) {
		t.Errorf("Failing = %+v, want it still failing since %v", f, t0)
	}
	if n := l.count("still broken"); n != 2 {
		t.Errorf("logged the error %d times, want once before and once after the restart", n)
	}
}

// A delivering consumer does its work outside the store: no transaction is
// open while it delivers. Its place moves after it delivers, so an error
// delivers the event again (at least once).
func TestADeliveringConsumerHoldsNoTransaction(t *testing.T) {
	st := openStore(t)
	other, err := sqlite.Open(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	c, l := &clock{t: t0}, &logs{}
	var delivered []int64
	fail := true
	d := newDispatcher(t, st, c, l, Consumer{Name: "sender", Types: []string{typeA}, Deliver: func(_ context.Context, e log.Envelope) error {
		// Another process can take the write lock while it delivers.
		tx, err := other.DB.Begin()
		if err != nil {
			return fmt.Errorf("the write lock was held while delivering: %w", err)
		}
		_ = tx.Rollback()
		delivered = append(delivered, e.Seq)
		if fail {
			return errors.New("the notifier failed")
		}
		return nil
	}})
	a1 := add(t, st, typeA, "1")
	d.pass(context.Background())
	if seq, _ := place(t, st, "sender"); seq != 0 {
		t.Errorf("place = %d after a failed delivery, want 0", seq)
	}
	if f := d.Failing(); len(f) != 1 || !strings.Contains(f[0].Error, "the notifier failed") {
		t.Errorf("Failing = %+v, want sender", f)
	}

	fail = false
	c.set(t0.Add(time.Second))
	d.pass(context.Background())
	if want := []int64{a1, a1}; !reflect.DeepEqual(delivered, want) {
		t.Errorf("delivered %v, want %v: again after the failure", delivered, want)
	}
	if seq, _ := place(t, st, "sender"); seq != a1 {
		t.Errorf("place = %d, want %d", seq, a1)
	}
	if len(d.Failing()) != 0 {
		t.Errorf("Failing = %+v, want none", d.Failing())
	}
}

// Run passes at once, then on each Wake.
func TestRunPassesOnWake(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	got := make(chan int64, 10)
	d := newDispatcher(t, st, c, l, Consumer{Name: "woken", Types: []string{typeA}, Handle: func(_ context.Context, _ sqlite.Tx, e log.Envelope) error {
		got <- e.Seq
		return nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.RunEvery(ctx, 0) // no timer: only Wake
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	for i := range 3 {
		seq := add(t, st, typeA, fmt.Sprint(i))
		d.Wake()
		select {
		case s := <-got:
			if s != seq {
				t.Fatalf("handled %d, want %d", s, seq)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("event %d wasn't handled after Wake", seq)
		}
	}
}

// Run stops when its context ends.
func TestRunStopsWithItsContext(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	d := newDispatcher(t, st, c, l)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't return after its context ended")
	}
}

// Consumers are a program's own: a name twice, no name, or not exactly one
// of Handle and Deliver is a mistake, and panics.
func TestNewDispatcherRefusesABadConsumer(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	h := func(context.Context, sqlite.Tx, log.Envelope) error { return nil }
	dl := func(context.Context, log.Envelope) error { return nil }
	for name, cs := range map[string][]Consumer{
		"no name":      {{Types: []string{typeA}, Handle: h}},
		"a name twice": {{Name: "x", Types: []string{typeA}, Handle: h}, {Name: "x", Types: []string{typeB}, Handle: h}},
		"neither":      {{Name: "x", Types: []string{typeA}}},
		"both":         {{Name: "x", Types: []string{typeA}, Handle: h, Deliver: dl}},
		"no types":     {{Name: "x", Handle: h}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("didn't panic")
				}
			}()
			NewDispatcher(st, cs, c.now, l.logf)
		})
	}
}

// A Deliver that never returns gives up at its consumer's Timeout: that
// consumer fails, and the others still get their events, as does the
// next pass. Stopping the dispatcher doesn't wait for it either.
func TestAHangingDeliveryBlocksNeitherTheOthersNorShutdown(t *testing.T) {
	st := openStore(t)
	l := &logs{}
	hang := make(chan struct{}) // never closed until the test ends
	t.Cleanup(func() { close(hang) })
	s := &seen{}
	d := NewDispatcher(st, []Consumer{
		{Name: "stuck", Types: []string{typeA}, Timeout: 50 * time.Millisecond, Deliver: func(context.Context, log.Envelope) error {
			<-hang // ignores its context, as a stuck program would
			return nil
		}},
		{Name: "after", Types: []string{typeA}, Handle: s.handle},
	}, (&clock{t: t0}).now, l.logf)
	if err := d.PlaceNew(); err != nil {
		t.Fatal(err)
	}
	seq := add(t, st, typeA, "x")

	d.Pass(context.Background())
	if got := s.got(); !reflect.DeepEqual(got, []int64{seq}) {
		t.Errorf("the consumer after a stuck one got %v, want [%d]", got, seq)
	}
	f := d.Failing()
	if len(f) != 1 || f[0].Consumer != "stuck" || !strings.Contains(f[0].Error, "50ms") {
		t.Errorf("Failing = %+v, want stuck, timed out after 50ms", f)
	}
	if got, _ := place(t, st, "stuck"); got != 0 {
		t.Errorf("stuck's place = %d, want 0: its event wasn't delivered", got)
	}

	// Stopping: a pass in a stuck Deliver returns once its context ends.
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	slow := NewDispatcher(st, []Consumer{{Name: "stuck2", Types: []string{typeA}, Timeout: time.Hour, Deliver: func(context.Context, log.Envelope) error {
		<-hang
		return nil
	}}}, (&clock{t: t0}).now, l.logf)
	if _, err := st.DB.Exec(`INSERT INTO event_consumer (consumer, last_seq) VALUES ('stuck2', 0)`); err != nil {
		t.Fatal(err)
	}
	go func() { slow.RunEvery(ctx, 0); close(stopped) }()
	time.Sleep(20 * time.Millisecond) // into its Deliver, or about to be
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("RunEvery didn't return while a Deliver hung")
	}
}

// A Deliver that stops when its timeout ends, and says how it went, is
// taken at its word: a best-effort consumer that gives up on a note
// returns nil, and its place moves on rather than retrying the note.
func TestADeliveryThatStopsAtItsTimeoutIsTakenAtItsWord(t *testing.T) {
	st := openStore(t)
	d := NewDispatcher(st, []Consumer{
		{Name: "gives-up", Types: []string{typeA}, Timeout: 50 * time.Millisecond, Deliver: func(ctx context.Context, _ log.Envelope) error {
			<-ctx.Done()
			return nil // best effort: it gave up on this one
		}},
	}, (&clock{t: t0}).now, (&logs{}).logf)
	if err := d.PlaceNew(); err != nil {
		t.Fatal(err)
	}
	seq := add(t, st, typeA, "x")
	d.Pass(context.Background())
	if f := d.Failing(); len(f) != 0 {
		t.Errorf("Failing = %+v, want none", f)
	}
	if got, _ := place(t, st, "gives-up"); got != seq {
		t.Errorf("place = %d, want %d", got, seq)
	}
}

// AfterHandled's f is called after a pass in which a consumer handled an
// event, once, and not after a pass that handled none: one with nothing
// new, or only events of a type no consumer reads.
func TestAfterHandledIsCalledOnlyWhenAnEventWasHandled(t *testing.T) {
	st := openStore(t)
	c, l := &clock{t: t0}, &logs{}
	s := &seen{}
	d := newDispatcher(t, st, c, l, Consumer{Name: "watcher", Types: []string{typeA}, Handle: s.handle})
	calls := 0
	d.AfterHandled(func() { calls++ })

	d.pass(context.Background())
	if calls != 0 {
		t.Fatalf("a pass with nothing new called f %d times, want 0", calls)
	}
	add(t, st, typeB, "1")
	d.pass(context.Background())
	if calls != 0 {
		t.Fatalf("a pass over a type nobody reads called f %d times, want 0", calls)
	}
	add(t, st, typeA, "2")
	d.pass(context.Background())
	if calls != 1 {
		t.Fatalf("a pass that handled one event called f %d times, want 1", calls)
	}
	add(t, st, typeA, "3")
	add(t, st, typeA, "4")
	d.Pass(context.Background())
	if calls != 2 {
		t.Errorf("a pass that handled two events called f %d times in all, want 2", calls)
	}
}
