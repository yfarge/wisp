package log

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log/internal/db"
	"wisp/lib/gateway/sqlite"
)

// ID is an event's id: qid::event:<uuidv7>.
type ID = qid.Of[qid.Event]

// Source is who wrote an event: the actor's kind, the agent, the task and
// pane it acted from, the workflow run, and the request wispd served. Each
// is left out of the stored JSON when empty.
type Source struct {
	Kind      string `json:"kind,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Task      string `json:"task,omitempty"`
	Pane      string `json:"pane,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// Envelope is one event as the log stores it (Decision 17). Seq is its
// place in commit order, which consumers keep theirs by. PartitionKey
// groups the events of one thing, from the payload by its type's key.
type Envelope struct {
	ID           ID
	Seq          int64
	Type         string
	Schema       int
	PartitionKey string
	Payload      json.RawMessage
	ProducedAt   time.Time
	Source       Source
}

// types maps each registered type to its partition key. Types register at
// init; it only grows.
var (
	typesMu sync.RWMutex
	types   = map[string]func(json.RawMessage) string{}
)

// Register names a type and how its partition key comes from its payload.
// Only a registered type is appended. Registering a type twice, an empty
// type or no key panics: it is a mistake in the program.
func Register(typ string, key func(payload json.RawMessage) string) {
	if typ == "" || key == nil {
		panic("log.Register needs a type and a key")
	}
	typesMu.Lock()
	defer typesMu.Unlock()
	if _, ok := types[typ]; ok {
		panic(fmt.Sprintf("log.Register: %s is registered twice", typ))
	}
	types[typ] = key
}

func keyOf(typ string) (func(json.RawMessage) string, bool) {
	typesMu.RLock()
	defer typesMu.RUnlock()
	key, ok := types[typ]
	return key, ok
}

// Append writes one event in tx with the next seq, stamped now when at is
// zero. Record and RecordIn call it. The type must be registered, and the
// payload must marshal to a JSON object.
func Append(tx sqlite.Execer, typ string, payload any, src Source, at time.Time) (ID, error) {
	return appendTo(tx, typ, payload, src, at)
}

// appendTo is Append through anything sqlc runs on, for Record.
func appendTo(tx sqlite.DBTX, typ string, payload any, src Source, at time.Time) (ID, error) {
	key, ok := keyOf(typ)
	if !ok {
		return "", fmt.Errorf("%s isn't a registered event type", typ)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("a %s event's payload: %v", typ, err)
	}
	if len(raw) == 0 || raw[0] != '{' { // Marshal writes no leading space
		return "", fmt.Errorf("a %s event's payload must be a JSON object, not %s", typ, raw)
	}
	source, err := json.Marshal(src)
	if err != nil {
		return "", fmt.Errorf("a %s event's source: %v", typ, err)
	}
	if at.IsZero() {
		at = time.Now()
	}
	id := qid.NewOf[qid.Event](at)
	return id, db.New(tx).InsertEvent(background, insertParams(id, typ, key(raw), raw, at, source))
}

// After returns up to limit events with seq > after, in seq order.
func After(q sqlite.Tx, after int64, limit int) ([]Envelope, error) {
	rows, err := db.New(q).EventsAfter(background, db.EventsAfterParams{After: after, MaxEvents: int64(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Envelope, 0, len(rows))
	for _, r := range rows {
		e, err := envelopeFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// Prune deletes the events of the given types produced before before whose
// seq is at most upTo, the place every consumer has passed, and reports how
// many it deleted. It never deletes the newest event, so the next event's
// seq is past every consumer's place: seq never goes back.
func Prune(q sqlite.DBTX, types []string, before time.Time, upTo int64) (int64, error) {
	if len(types) == 0 {
		return 0, nil
	}
	return db.New(q).PruneEvents(background, db.PruneEventsParams{Before: sqlite.Stamp(before), UpTo: upTo, Types: types})
}
