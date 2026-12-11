package log

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"wisp/lib/common/qid"
	"wisp/lib/common/timefmt"
	"wisp/lib/domain-platform-events/log/internal/db"
	"wisp/lib/gateway/sqlite"
)

// insertParams is what Record stores of an event. An empty task id, repo,
// acting task, pane or run id is NULL.
func insertParams(e Event, detail sql.NullString) db.InsertEventParams {
	return db.InsertEventParams{
		At: timefmt.Stamp(e.At), Kind: e.Kind, Task: e.Task,
		TaskID: sqlite.NullText(string(e.TaskID)), Repo: sqlite.NullText(e.Repo),
		Actor: e.Actor.Kind, ActorTask: sqlite.NullText(e.Actor.Task),
		ActorPane: sqlite.NullText(e.Actor.Pane), Detail: detail, RunID: sqlite.NullText(string(e.RunID)),
	}
}

// findParams is a Find's filters: an empty one is NULL, which matches any.
func findParams(kind, task, repo string, taskID qid.Qid) db.FindEventsParams {
	return db.FindEventsParams{
		Kind: sqlite.NullText(kind), Task: sqlite.NullText(task), Repo: sqlite.NullText(repo),
		TaskID: sqlite.NullText(string(taskID)),
	}
}

// eventFromRow reads an event. A NULL task id, repo, acting task, pane or
// run id reads as "", and a NULL detail as none.
func eventFromRow(r db.FindEventsRow) (Event, error) {
	e := Event{
		Kind: r.Kind, Task: r.Task, TaskID: qid.Qid(sqlite.Text(r.TaskID)), Repo: sqlite.Text(r.Repo),
		Actor: Actor{Kind: r.Actor, Task: sqlite.Text(r.ActorTask), Pane: sqlite.Text(r.ActorPane)},
		RunID: qid.Qid(sqlite.Text(r.RunID)),
	}
	e.At, _ = sqlite.ParseTime(r.At) // an at that isn't a time reads as the zero time, as the old code did
	if r.Detail.Valid {
		if err := json.Unmarshal([]byte(r.Detail.String), &e.Detail); err != nil {
			return Event{}, fmt.Errorf("a %s event's detail: %v", e.Kind, err)
		}
	}
	return e, nil
}
