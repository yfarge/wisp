package wispd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-status/status"
	gwnotify "wisp/lib/gateway/notify"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// happened is an event type only these tests write.
const happened = "wispd-test.happened"

func init() {
	log.Register(happened, func(json.RawMessage) string { return "" })
}

// appendEvent writes a happened event from another connection, as another
// wisp process would.
func appendEvent(t *testing.T, path string) int64 {
	t.Helper()
	st, err := sqlite.OpenCurrent(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := log.Append(st.DB, happened, map[string]string{}, log.Source{Kind: "user"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	var seq int64
	if err := st.DB.QueryRow(`SELECT MAX(seq) FROM event`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

// handled records the seqs a consumer was handed.
type handled struct {
	mu   sync.Mutex
	seqs []int64
}

func (h *handled) handle(_ context.Context, _ sqlite.Tx, e log.Envelope) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seqs = append(h.seqs, e.Seq)
	return nil
}

func (h *handled) has(seq int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.seqs {
		if s == seq {
			return true
		}
	}
	return false
}

// wispd places its consumers before its first drain, so what the drain
// writes is handed to them, not passed over as history (F21).
func TestRunDispatchesWhatItsStartDrainWrites(t *testing.T) {
	p := clienttest.Paths(t)
	s := openSpool(t, p)
	if err := s.Put(envelope(t)); err != nil {
		t.Fatal(err)
	}
	h := &handled{}
	var wrote int64
	opts := options(t, p)
	opts.Consumers = []consumer.Consumer{{Name: "test", Types: []string{happened}, Handle: h.handle}}
	opts.Apply = func(context.Context, []wire.HookEnvelope) error {
		wrote = appendEvent(t, p.DB)
		return nil
	}
	start(t, opts)
	if wrote == 0 {
		t.Fatal("the start drain didn't apply the spooled envelope")
	}
	eventually(t, "the event the start drain wrote wasn't handed to the consumer", func() bool { return h.has(wrote) })
}

// Events another process writes are handed on at the dispatcher's next
// pass, on its timer.
func TestRunDispatchesWhatOthersWrite(t *testing.T) {
	p := clienttest.Paths(t)
	h := &handled{}
	opts := options(t, p)
	opts.DispatchEvery = tick
	opts.Consumers = []consumer.Consumer{{Name: "test", Types: []string{happened}, Handle: h.handle}}
	start(t, opts)
	seq := appendEvent(t, p.DB)
	eventually(t, "an event another process wrote wasn't handed to the consumer", func() bool { return h.has(seq) })
}

// GET /v1/doctor lists each failing consumer, since when, and its error.
func TestDoctorListsAFailingConsumer(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	opts.Now = func() time.Time { return at }
	opts.DispatchEvery = tick
	opts.Consumers = []consumer.Consumer{
		{Name: "broken", Types: []string{happened}, Handle: func(context.Context, sqlite.Tx, log.Envelope) error {
			return errors.New("it broke")
		}},
		{Name: "fine", Types: []string{happened}, Handle: (&handled{}).handle},
	}
	start(t, opts)
	appendEvent(t, p.DB)

	c := client.New(p.Socket, client.WithBuild(opts.Build))
	var d wire.Doctor
	eventually(t, "doctor doesn't list the failing consumer", func() bool {
		d = wire.Doctor{}
		if err := c.Do(context.Background(), 5*time.Second, http.MethodGet, wire.PathDoctor, nil, &d); err != nil {
			t.Fatal(err)
		}
		return len(d.Consumers) > 0
	})
	if len(d.Consumers) != 1 {
		t.Fatalf("Consumers = %+v, want only broken", d.Consumers)
	}
	got := d.Consumers[0]
	if got.Name != "broken" || !got.FailingSince.Equal(at) || !strings.Contains(got.Error, "it broke") {
		t.Errorf("Consumers[0] = %+v, want broken, failing since %v, with its error", got, at)
	}
}

// WISP_TEST_CHORES=manual turns the dispatcher's timer off only in a test
// build (-tags wisptest). This test runs in a production build, which
// ignores it (F5).
func TestAProductionBuildIgnoresWISP_TEST_CHORES(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("WISP_TEST_CHORES", "manual")
	opts, err := DefaultOptions()
	if err != nil {
		t.Fatal(err)
	}
	if opts.ManualChores {
		t.Error("ManualChores is set in a production build")
	}
	if opts.DispatchEvery != time.Second || opts.StatusEvery != 5*time.Second || opts.NotifyEvery != 250*time.Millisecond || opts.EventsEvery != time.Hour {
		t.Errorf("DispatchEvery, StatusEvery, NotifyEvery, EventsEvery = %v, %v, %v, %v; want 1s, 5s, 250ms, 1h", opts.DispatchEvery, opts.StatusEvery, opts.NotifyEvery, opts.EventsEvery)
	}

	// Nor does it serve the test routes.
	p := clienttest.Paths(t)
	start(t, options(t, p))
	err = client.New(p.Socket, client.WithBuild("b-test")).Do(context.Background(), 5*time.Second, http.MethodPost, "/v1/test/chores/status", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not_found") {
		t.Errorf("POST /v1/test/chores/status = %v, want 404", err)
	}
}

// wispd's chores run on their own timers: the status check passes once
// at the start and then every StatusEvery, however often the queue is
// read; ManualChores turns both off.
func TestTheStatusChoreRunsOnItsTimerAlone(t *testing.T) {
	for _, manual := range []bool{false, true} {
		p := clienttest.Paths(t)
		opts := options(t, p)
		var mu sync.Mutex
		passes := 0
		opts.StatusEvery, opts.NotifyEvery, opts.ManualChores = time.Hour, time.Hour, manual
		opts.StatusPass = func(context.Context) { mu.Lock(); passes++; mu.Unlock() }
		opts.NotifyPass = func(context.Context) {}
		r := start(t, opts)
		c := client.New(p.Socket, client.WithBuild(opts.Build))
		for range 20 {
			var q wire.Queue
			if err := c.Do(context.Background(), 5*time.Second, http.MethodGet, wire.PathQueue, nil, &q); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(5 * tick)
		r.cancel()
		if err := r.result(t); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		want := 1
		if manual {
			want = 0
		}
		if passes != want {
			t.Errorf("manual %v: %d status passes, want %d", manual, passes, want)
		}
		mu.Unlock()
	}
}

// A consumer wispd can't place at its start is tried again before the
// first drain, so the events that drain writes still reach it (7b.16 M1).
func TestRunRetriesPlacingAConsumerBeforeItsFirstDrain(t *testing.T) {
	p := clienttest.Paths(t)
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER no_place BEFORE INSERT ON event_consumer BEGIN SELECT RAISE(ABORT, 'not now'); END`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	s := openSpool(t, p)
	if err := s.Put(envelope(t)); err != nil {
		t.Fatal(err)
	}
	h := &handled{}
	var wrote int64
	opts := options(t, p)
	opts.Consumers = []consumer.Consumer{{Name: "test", Types: []string{happened}, Handle: h.handle}}
	opts.Apply = func(context.Context, []wire.HookEnvelope) error {
		wrote = appendEvent(t, p.DB)
		return nil
	}
	go func() {
		time.Sleep(10 * tick)
		st, err := sqlite.OpenCurrent(p.DB)
		if err != nil {
			t.Error(err)
			return
		}
		defer st.Close()
		if _, err := st.DB.Exec(`DROP TRIGGER no_place`); err != nil {
			t.Error(err)
		}
	}()
	start(t, opts)
	if wrote == 0 {
		t.Fatal("the start drain didn't apply the spooled envelope")
	}
	eventually(t, "the event the start drain wrote wasn't handed to the consumer", func() bool { return h.has(wrote) })
}

// A consumer's name is its place in the log: one renamed is a new consumer,
// which starts at the end and misses what came before. These are the
// names wispd's note consumers keep (F24).
func TestTheNoteConsumersKeepTheirNames(t *testing.T) {
	opts := Options{Notifier: gwnotify.FromEnv()}
	var names []string
	for _, c := range noteConsumers(opts.withDefaults()) {
		names = append(names, c.Name)
	}
	if want := []string{"status/notify", "desktop"}; strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("names = %q, want %q", names, want)
	}
	if got := noteConsumers(Options{}.withDefaults()); len(got) != 0 {
		t.Errorf("with no notifier: %d consumers, want none", len(got))
	}
}

// wispd runs the events chore at its start, then hourly. Only the
// consumers it runs hold pruning back: the row a renamed consumer left,
// at its old place, doesn't (F24).
func TestRunPrunesAgentActivityForTheConsumersItRuns(t *testing.T) {
	p := clienttest.Paths(t)
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{status.Changed, status.Changed, happened} {
		if _, err := log.Append(st.DB, typ, map[string]string{}, log.Source{Kind: "agent"}, at.Add(-8*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO event_consumer (consumer, last_seq) VALUES ('renamed', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	opts := options(t, p)
	opts.Now = func() time.Time { return at }
	opts.EventsEvery = time.Hour
	opts.Consumers = []consumer.Consumer{{Name: "test", Types: []string{happened}, Handle: (&handled{}).handle}}
	start(t, opts)
	eventually(t, "the week-old status changes weren't pruned", func() bool {
		st, err := sqlite.OpenCurrent(p.DB)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM event WHERE type = ?`, status.Changed).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0
	})
}

// Each chore gets a timer of its own period, the events chore included;
// one whose period is 0, or that has no pass, gets none, and
// ManualChores gives none a timer.
func TestEachChoreRunsOnItsOwnTimerUnlessManual(t *testing.T) {
	pass := func(context.Context) {}
	opts := Options{StatusEvery: 5 * time.Second, NotifyEvery: 0, EventsEvery: time.Hour}
	var got []time.Duration
	for _, c := range timedChores(opts, pass, pass, pass) {
		got = append(got, c.every)
	}
	if want := []time.Duration{5 * time.Second, time.Hour}; !slices.Equal(got, want) {
		t.Errorf("timers = %v, want %v", got, want)
	}
	if got := timedChores(opts, pass, nil, nil); len(got) != 1 {
		t.Errorf("with no notify or events pass: %d timers, want the status chore's alone", len(got))
	}
	opts.ManualChores = true
	if got := timedChores(opts, pass, pass, pass); len(got) != 0 {
		t.Errorf("manual chores: %d timers, want none", len(got))
	}
}
