package log

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/gateway/sqlite"
)

// These run the log against the real schema from sqlite.Open, so it can't
// drift from the event table unnoticed.
func openRealStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRoundTripsEveryFieldThroughTheRealSchema(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	full := Event{
		At: at, Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "backend",
		Actor:  Actor{Kind: Agent, Task: "other", Pane: paneID},
		Detail: map[string]any{"from": "a", "to": "b"},
	}
	if err := Record(st.DB, full); err != nil {
		t.Fatal(err)
	}
	bare := Event{At: at.Add(time.Second), Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: User}}
	if err := Record(st.DB, bare); err != nil {
		t.Fatal(err)
	}
	routerErr := Event{At: at.Add(2 * time.Second), Kind: RouterError, Actor: Actor{Kind: Agent}, Detail: map[string]any{"error": "x"}}
	if err := Record(st.DB, routerErr); err != nil {
		t.Fatal(err)
	}

	got, err := Find(st.DB, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Kind != RouterError || got[1].Kind != TaskArchived || got[2].Kind != WorktreeAdded {
		t.Fatalf("events = %+v, want router_error, task_archived, worktree_added", got)
	}
	g := got[2]
	if !g.At.Equal(at) || g.Kind != full.Kind || g.Task != "feat" || g.TaskID != taskID || g.Repo != "backend" || !reflect.DeepEqual(g.Actor, full.Actor) {
		t.Errorf("full event = %+v, want %+v", g, full)
	}
	if g.Detail["from"] != "a" || g.Detail["to"] != "b" {
		t.Errorf("detail = %v, want from a to b", g.Detail)
	}
	b := got[1]
	if !b.At.Equal(bare.At) || b.TaskID != "" || b.Repo != "" || !reflect.DeepEqual(b.Actor, bare.Actor) || b.Detail != nil {
		t.Errorf("bare event = %+v, want empty optional fields and no detail", b)
	}
	r := got[0]
	if !r.At.Equal(routerErr.At) || r.Task != "" || !reflect.DeepEqual(r.Actor, routerErr.Actor) || r.Detail["error"] != "x" {
		t.Errorf("router error = %+v, want no task and its detail", r)
	}
}

// RecordIn takes the actor and the run from the context: an event written
// inside a workflow run names the run and its caller. Without them the
// event's own actor is kept, and run_id is NULL.
func TestRecordInNamesTheRun(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	agent := actor.Actor{Kind: Agent, Task: "other", TaskID: string(otherID), Pane: paneID,
		Scope: actor.Scope{Tasks: []string{string(taskID)}}}
	inRun := WithRun(actor.With(context.Background(), agent), runID)
	if got := RunOf(inRun); got != runID {
		t.Errorf("RunOf = %q, want %q", got, runID)
	}
	if got := RunOf(context.Background()); got != "" {
		t.Errorf("RunOf(no run) = %q, want none", got)
	}

	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordIn(inRun, tx, Event{At: at, Kind: TaskCreated, Task: "feat", TaskID: taskID}); err != nil {
		t.Fatal(err)
	}
	if err := RecordIn(context.Background(), tx, Event{At: at.Add(time.Second), Kind: AboutSet, Task: "feat", Actor: Actor{Kind: User}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := Find(st.DB, "", "", "", "")
	if err != nil || len(got) != 2 {
		t.Fatalf("events = %+v (%v), want 2", got, err)
	}
	if got[1].RunID != runID {
		t.Errorf("run_id = %q, want %q", got[1].RunID, runID)
	}
	if want := (Actor{Kind: Agent, Task: "other", Pane: paneID}); !reflect.DeepEqual(got[1].Actor, want) {
		t.Errorf("actor = %+v, want the context's %+v", got[1].Actor, want)
	}
	var runIDs []sql.NullString
	rows, err := st.DB.Query("SELECT json_extract(source, '$.run_id') FROM event ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var r sql.NullString
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		runIDs = append(runIDs, r)
	}
	if len(runIDs) != 2 || runIDs[1].Valid || got[0].Actor.Kind != User {
		t.Errorf("the event outside a run: run_id = %v, actor = %+v; want none and the user", runIDs, got[0].Actor)
	}

	// With no actor in the event or the context, there is no one to record.
	if err := RecordIn(context.Background(), st.DB, Event{Kind: TaskCreated, Task: "feat"}); err == nil {
		t.Error("RecordIn with no actor succeeded, want an error")
	}
}
