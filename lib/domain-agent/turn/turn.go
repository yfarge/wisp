package turn

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/turn/internal/db"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

// InboxKeep is how long the inbox keeps an applied envelope's id. An
// envelope older than that can't be told from a copy already applied, so
// wispd drops it unapplied, and its id is then no longer needed.
const InboxKeep = 7 * 24 * time.Hour

// CallsKeep is how long a tool call is kept once it ended or timed out
// (7b-5 F17). Nothing records a tool call: the ! commands they would have
// told from the agent's own were dropped (Decision 37), so ForgetCalls
// finds none to delete.
const CallsKeep = 24 * time.Hour

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// The events of an agent's turn, each with a Turn as its payload and its
// agent's id as its partition key.
const (
	// Started is recorded when you send the agent a message.
	Started = "turn.started"
	// Ended is recorded when the agent stops, its turn over.
	Ended = "turn.ended"
)

// Turn is a turn event's payload: whose turn, in which pane and harness
// session.
type Turn struct {
	AgentID   agent.ID `json:"agent_id"`
	PaneID    pane.ID  `json:"pane_id"`
	SessionID string   `json:"session_id,omitempty"` // the harness's conversation
}

func init() {
	log.Register(Started, agentKey)
	log.Register(Ended, agentKey)
}

func agentKey(payload json.RawMessage) string {
	var t Turn
	_ = json.Unmarshal(payload, &t) // Append wrote it, so it is an object
	return string(t.AgentID)
}

// Record appends a turn event of typ, as of at, in the caller's
// transaction.
func Record(tx sqlite.Execer, typ string, t Turn, src log.Source, at time.Time) error {
	if typ != Started && typ != Ended {
		return fmt.Errorf("%s isn't a turn event", typ)
	}
	_, err := log.Append(tx, typ, t, src, at)
	return err
}

// Claim puts a hook envelope's id in the inbox, in the transaction that
// applies it, and reports whether it was new. A second copy of the
// envelope, posted again or replayed from the spool, finds it taken and
// applies nothing. at is when the id's week in the inbox starts: when it
// applied, or the envelope's own time when that is later.
func Claim(tx sqlite.Execer, id, harness string, at time.Time) (bool, error) {
	n, err := db.New(tx).AddToInbox(background, db.AddToInboxParams{ID: id, Harness: harness, AppliedAt: sqlite.Stamp(at)})
	return n == 1, err
}

// Applied reports whether a hook envelope was applied: its id is in the
// inbox.
func Applied(q sqlite.DBTX, id string) (bool, error) {
	return db.New(q).InInbox(background, id)
}

// Forget deletes the inbox's ids applied before before, and reports how
// many it deleted.
func Forget(q sqlite.DBTX, before time.Time) (int64, error) {
	return db.New(q).ForgetInbox(background, sqlite.Stamp(before))
}

// ForgetCalls deletes the tool calls whose end, or timeout, came before
// before, and reports how many it deleted. A call with no end yet, as a
// background call's, stays. wispd's events chore runs it hourly.
func ForgetCalls(q sqlite.DBTX, before time.Time) (int64, error) {
	return db.New(q).ForgetCalls(background, sqlite.Stamp(before))
}
