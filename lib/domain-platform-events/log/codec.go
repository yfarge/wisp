package log

import (
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/timefmt"
	"wisp/lib/domain-platform-events/log/internal/db"
	"wisp/lib/gateway/sqlite"
)

// insertParams is what Append stores of an event.
func insertParams(id ID, typ, key string, payload json.RawMessage, at time.Time, source []byte) db.InsertEventParams {
	return db.InsertEventParams{
		ID: string(id), Type: typ, PartitionKey: key, Payload: string(payload),
		ProducedAt: timefmt.Stamp(at), Source: string(source),
	}
}

// findParams is a Find's filters: an empty one is NULL, which matches any.
func findParams(kind, task, repo string, taskID qid.Qid) db.FindEventsParams {
	return db.FindEventsParams{
		Type: sqlite.NullText(kind), Task: sqlite.NullText(task), Repo: sqlite.NullText(repo),
		TaskID: sqlite.NullText(string(taskID)),
	}
}

// envelopeFromRow reads an event as stored. A produced_at that isn't a
// time reads as the zero time, as the old code read an at.
func envelopeFromRow(r db.Event) (Envelope, error) {
	e := Envelope{
		ID: ID(r.ID), Seq: r.Seq, Type: r.Type, Schema: int(r.Schema), PartitionKey: r.PartitionKey,
		Payload: json.RawMessage(r.Payload),
	}
	e.ProducedAt, _ = sqlite.ParseTime(r.ProducedAt)
	if err := json.Unmarshal([]byte(r.Source), &e.Source); err != nil {
		return Envelope{}, fmt.Errorf("a %s event's source: %v", r.Type, err)
	}
	return e, nil
}

// detailKeeps are the keys an old kind's writer puts in its detail as
// well as in the event's own fields: hook_blocked's names its repo
// (apps/hooks/hook_router.go). Find leaves them in the detail, as it read
// them before the envelope.
var detailKeeps = map[string]string{HookBlocked: "repo"}

// eventFromRow reads an event as Record wrote it: the task, its id and the
// repo come out of the payload, and what is left is the detail, none when
// nothing is. The actor (its kind, task and pane, as before the envelope)
// and the run are the source's; Source has all of it.
func eventFromRow(r db.Event) (Event, error) {
	env, err := envelopeFromRow(r)
	if err != nil {
		return Event{}, err
	}
	var detail map[string]any
	if err := json.Unmarshal(env.Payload, &detail); err != nil {
		return Event{}, fmt.Errorf("a %s event's payload: %v", r.Type, err)
	}
	take := func(k string) string {
		s, _ := detail[k].(string)
		if detailKeeps[r.Type] != k {
			delete(detail, k)
		}
		return s
	}
	src := env.Source
	e := Event{
		At: env.ProducedAt, Kind: env.Type, Task: take("task"), TaskID: qid.Qid(take("task_id")), Repo: take("repo"),
		Actor: Actor{Kind: src.Kind, Task: src.Task, Pane: src.Pane},
		RunID: qid.Qid(src.RunID),
		ID:    env.ID, Seq: env.Seq, Type: env.Type, Payload: env.Payload, Source: src,
	}
	if len(detail) > 0 {
		e.Detail = detail
	}
	return e, nil
}
