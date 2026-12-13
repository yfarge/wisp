package wire

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewEnvelopeGetsATimeOrderedID(t *testing.T) {
	now := time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC)
	a, err := NewEnvelope("claude", "Stop", []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewEnvelope("claude", "Stop", []byte(`{}`), now.Add(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []HookEnvelope{a, b} {
		id, err := uuid.Parse(e.ID)
		if err != nil || id.Version() != 7 {
			t.Errorf("id %q is not a UUIDv7 (err %v)", e.ID, err)
		}
	}
	if a.ID >= b.ID {
		t.Errorf("ids don't sort in time order: %s, %s", a.ID, b.ID)
	}
	if a.Format != 1 {
		t.Errorf("Format = %d, want 1", a.Format)
	}
	if !a.At.Equal(now) {
		t.Errorf("At = %v, want %v", a.At, now)
	}
}

func TestEnvelopeRoundTripsThroughJSON(t *testing.T) {
	now := time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC)
	e, err := NewEnvelope("claude", "PreToolUse", []byte(`{"tool":"Bash"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	e.Pane, e.PPID, e.Cwd, e.Agent = "%3", 99, "/work", "agent-1"
	e.TmuxSocket, e.WsPane = "/tmp/tmux-501/default", "qid::pane:00000000-0000-7000-8000-000000000001"
	e.Owner = &HookOwner{PID: 7, Started: "Sun Dec 13 12:00:00 2026", Args: []string{"claude", "--model", "opus"}}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var got HookEnvelope
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, e) {
		t.Errorf("round trip changed the envelope:\n got %+v\nwant %+v", got, e)
	}
	if err := got.Valid(); err != nil {
		t.Errorf("Valid: %v", err)
	}
}

func TestValidRefusesABadEnvelope(t *testing.T) {
	good, err := NewEnvelope("claude", "Stop", []byte(`{}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v4 := uuid.NewString()
	for _, tc := range []struct {
		name   string
		mutate func(*HookEnvelope)
	}{
		{"unknown format", func(e *HookEnvelope) { e.Format = 2 }},
		{"id is not a uuid", func(e *HookEnvelope) { e.ID = "nope" }},
		{"id is a v4", func(e *HookEnvelope) { e.ID = v4 }},
		// The id names the spool file, so it has one spelling: uuid.Parse takes others.
		{"id as a urn", func(e *HookEnvelope) { e.ID = "urn:uuid:" + e.ID }},
		{"id in braces", func(e *HookEnvelope) { e.ID = "{" + e.ID + "}" }},
		{"id in uppercase", func(e *HookEnvelope) { e.ID = strings.ToUpper(e.ID) }},
		{"id without hyphens", func(e *HookEnvelope) { e.ID = strings.ReplaceAll(e.ID, "-", "") }},
		{"no harness", func(e *HookEnvelope) { e.Harness = "" }},
		{"no event", func(e *HookEnvelope) { e.Event = "" }},
		{"payload is not json", func(e *HookEnvelope) { e.Payload = json.RawMessage(`{bad`) }},
		{"no payload", func(e *HookEnvelope) { e.Payload = nil }},
	} {
		e := good
		tc.mutate(&e)
		if err := e.Valid(); err == nil {
			t.Errorf("%s: Valid returned nil", tc.name)
		}
	}
	if err := good.Valid(); err != nil {
		t.Errorf("good envelope: %v", err)
	}
	if _, err := NewEnvelope("claude", "Stop", []byte(`{bad`), time.Now()); err == nil {
		t.Error("NewEnvelope accepted a payload that isn't JSON")
	}
}

// An envelope of a newer format is one this build can't read, but a newer
// one can: Newer tells it from one that is broken.
func TestNewerTellsALaterFormatFromABrokenOne(t *testing.T) {
	e, err := NewEnvelope("claude", "Stop", []byte(`{}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if e.Newer() {
		t.Error("this build's format is newer")
	}
	e.Format = EnvelopeFormat + 1
	if !e.Newer() || e.Valid() == nil {
		t.Errorf("format %d: Newer %v, Valid %v; want newer and not valid", e.Format, e.Newer(), e.Valid())
	}
	e.Format = 0
	if e.Newer() {
		t.Error("format 0 is newer")
	}
}

// A hook's answer is what it prints, the verdict on the tokens it sent,
// by their place in the header, and the error that applying it met. An
// answer with none of them is {}.
func TestAHookAnswerRoundTrips(t *testing.T) {
	data, err := json.Marshal(HookAnswer{})
	if err != nil || string(data) != `{}` {
		t.Fatalf("an empty answer = %s, %v; want {}", data, err)
	}
	a := HookAnswer{Stdout: "hi\n", Tokens: &HeldVerdict{Dead: []int{0, 2}}, Error: &Error{Code: "conflict", Message: "busy"}}
	data, err = json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var got HookAnswer
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, a) {
		t.Errorf("round trip = %+v, %v; want %+v", got, err, a)
	}
	if strings.Contains(string(data), "token\"") {
		t.Errorf("the answer carries a token field: %s", data)
	}
}

// A wisp pane command's envelope carries its own payload, with only the
// fields it sets.
func TestAPaneHookRoundTrips(t *testing.T) {
	data, err := json.Marshal(PaneHook{Status: "working", Agent: "claude"})
	if err != nil || string(data) != `{"status":"working","agent":"claude"}` {
		t.Fatalf("a pane-status payload = %s, %v", data, err)
	}
	e, err := NewEnvelope(HarnessWisp, EventPaneSetResume, mustJSON(t, PaneHook{Command: []string{"claude", "--resume", "s1"}}), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got PaneHook
	if err := json.Unmarshal(e.Payload, &got); err != nil || !reflect.DeepEqual(got.Command, []string{"claude", "--resume", "s1"}) {
		t.Errorf("payload = %+v, %v", got, err)
	}
	for _, ev := range []string{EventPaneRegister, EventPaneSeen, EventPaneStatus, EventPaneSetResume} {
		if !strings.HasPrefix(ev, "pane-") {
			t.Errorf("event %q isn't a pane event", ev)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
