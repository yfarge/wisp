package wispd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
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
	if opts.DispatchEvery != time.Second {
		t.Errorf("DispatchEvery = %v, want 1s", opts.DispatchEvery)
	}
}
