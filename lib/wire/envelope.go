package wire

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const EnvelopeFormat = 1

// HookEnvelope is one hook call, as sent to wispd or left in the spool.
// It only gains optional fields; an incompatible change is a new format.
// Its ID stays a bare UUIDv7, not a qid: once the event log takes the
// envelope's shape, an event made from a hook gets qid::event:<ID>.
type HookEnvelope struct {
	Format  int             `json:"format"`
	ID      string          `json:"id"`      // UUIDv7: the idempotency key and the spool file's name
	At      time.Time       `json:"at"`      // when the hook ran; orders late events
	Harness string          `json:"harness"` // claude
	Event   string          `json:"event"`
	Pane    string          `json:"pane,omitempty"` // $TMUX_PANE
	PPID    int             `json:"ppid,omitempty"`
	Cwd     string          `json:"cwd,omitempty"`
	Agent   string          `json:"agent,omitempty"` // the agent id from WISP_AGENT, never its secret
	Payload json.RawMessage `json:"payload"`         // the harness's hook input, its known fields only

	// What only the hook can read, for wispd to apply it by.
	TmuxSocket string     `json:"tmux_socket,omitempty"` // the socket of the hook's tmux server
	WsPane     string     `json:"ws_pane,omitempty"`     // the pane's @ws_pane when the hook ran
	Owner      *HookOwner `json:"owner,omitempty"`       // the agent's process, sent with SessionStart
}

// HookOwner is the agent's own process, as the hook found it among its
// parents: SessionStart records it to resume the conversation by.
type HookOwner struct {
	PID     int      `json:"pid"`
	Started string   `json:"started,omitempty"` // ps's lstart, to tell a reused pid
	Args    []string `json:"args,omitempty"`
}

// NewEnvelope wraps a hook's payload with a fresh id. The payload must be JSON.
func NewEnvelope(harness, event string, payload []byte, now time.Time) (HookEnvelope, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return HookEnvelope{}, fmt.Errorf("new envelope id: %w", err)
	}
	e := HookEnvelope{
		Format:  EnvelopeFormat,
		ID:      id.String(),
		At:      now,
		Harness: harness,
		Event:   event,
		Payload: json.RawMessage(payload),
	}
	if err := e.Valid(); err != nil {
		return HookEnvelope{}, err
	}
	return e, nil
}

// Newer reports whether the envelope is of a format later than this
// build's: one a newer wispd reads, so it is kept, not thrown away.
func (e HookEnvelope) Newer() bool { return e.Format > EnvelopeFormat }

// Valid reports why the envelope can't be used, or nil.
func (e HookEnvelope) Valid() error {
	if e.Format != EnvelopeFormat {
		return fmt.Errorf("envelope format %d is not %d", e.Format, EnvelopeFormat)
	}
	// One spelling only, lowercase with hyphens: the id names the spool file.
	if id, err := uuid.Parse(e.ID); err != nil || id.Version() != 7 || id.String() != e.ID {
		return fmt.Errorf("envelope id %q is not a UUIDv7 in lowercase with hyphens", e.ID)
	}
	if e.Harness == "" {
		return fmt.Errorf("envelope has no harness")
	}
	if e.Event == "" {
		return fmt.Errorf("envelope has no event")
	}
	if !json.Valid(e.Payload) {
		return fmt.Errorf("envelope payload is not JSON")
	}
	return nil
}

// Made is when the hook made the envelope, by its id (a UUIDv7 carries its
// time to the millisecond); false when the id isn't a UUIDv7.
func (e HookEnvelope) Made() (time.Time, bool) {
	id, err := uuid.Parse(e.ID)
	if err != nil || id.Version() != 7 {
		return time.Time{}, false
	}
	sec, nsec := id.Time().UnixTime()
	return time.Unix(sec, nsec).UTC(), true
}
