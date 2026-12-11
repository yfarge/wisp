package log

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

var (
	taskID  = qidtest.ID[qid.Task](1).Qid()
	otherID = qidtest.ID[qid.Task](2).Qid()
	paneID  = string(qidtest.ID[qid.Pane](1))
	runID   = qidtest.ID[qid.Run](1).Qid()
)

// eventsTable is the event table as wisp's store creates it.
const eventsTable = `CREATE TABLE event (
  id         INTEGER PRIMARY KEY,
  at         TEXT NOT NULL,
  kind       TEXT NOT NULL,
  task       TEXT NOT NULL,
  task_id    TEXT,
  repo       TEXT,
  actor      TEXT NOT NULL,
  actor_task TEXT,
  actor_pane TEXT,
  detail     TEXT,
  run_id     TEXT
)`

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(eventsTable); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestFindFiltersAndListsNewestFirst(t *testing.T) {
	st := openDB(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for i, e := range []Event{
		{At: at, Kind: TaskCreated, Task: "feat", TaskID: taskID, Actor: Actor{Kind: "user"}},
		{At: at.Add(time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "backend", Actor: Actor{Kind: "user"}},
		{At: at.Add(2 * time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "frontend",
			Actor: Actor{Kind: "agent", Task: "other", Pane: paneID}},
		{At: at.Add(3 * time.Second), Kind: TaskRenamed, Task: "feat2", TaskID: taskID,
			Actor: Actor{Kind: "user"}, Detail: map[string]any{"from": "feat", "to": "feat2"}},
	} {
		if err := Record(st, e); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}

	all, err := Find(st, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].Kind != TaskRenamed || all[3].Kind != TaskCreated {
		t.Fatalf("all events = %+v, want 4, newest first", all)
	}
	if got := all[0].Detail; got["from"] != "feat" || got["to"] != "feat2" {
		t.Errorf("rename detail = %v, want from feat to feat2", got)
	}
	if !all[3].At.Equal(at) {
		t.Errorf("at = %v, want %v", all[3].At, at)
	}

	added, err := Find(st, WorktreeAdded, "feat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0].Repo != "frontend" {
		t.Fatalf("feat's worktree_added = %+v, want frontend then backend", added)
	}
	if want := (Actor{Kind: "agent", Task: "other", Pane: paneID}); !reflect.DeepEqual(added[0].Actor, want) {
		t.Errorf("actor = %+v, want %+v", added[0].Actor, want)
	}

	backend, err := Find(st, "", "", "backend", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(backend) != 1 || backend[0].Kind != WorktreeAdded || backend[0].TaskID != taskID {
		t.Errorf("backend's events = %+v, want its worktree_added", backend)
	}
}

func TestRecordStampsNowWhenNoTimeIsGiven(t *testing.T) {
	st := openDB(t)
	before := time.Now()
	if err := Record(st, Event{Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: "user"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st, TaskArchived, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].At.Before(before.Add(-time.Second)) {
		t.Errorf("events = %+v, want one stamped now", got)
	}
	if got[0].Detail != nil {
		t.Errorf("detail = %v, want none", got[0].Detail)
	}
}

func TestRecordRefusesAnEventWithNoKindTaskOrActor(t *testing.T) {
	st := openDB(t)
	for _, e := range []Event{
		{Task: "feat", Actor: Actor{Kind: "user"}},
		{Kind: TaskCreated, Actor: Actor{Kind: "user"}},
		{Kind: TaskCreated, Task: "feat"},
	} {
		if err := Record(st, e); err == nil {
			t.Errorf("Record(%+v) succeeded, want an error", e)
		}
	}
}

// The hook router can fail before it knows the task (bad input, a cwd
// it can't place): its error is still worth a record.
func TestRecordTakesARouterErrorWithNoTask(t *testing.T) {
	st := openDB(t)
	if err := Record(st, Event{Kind: RouterError, Actor: Actor{Kind: Agent}, Detail: map[string]any{"error": "x"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st, RouterError, "", "", "")
	if err != nil || len(got) != 1 || got[0].Task != "" {
		t.Errorf("events = %+v (%v), want one with no task", got, err)
	}
}

// A task keeps its qid across a rename, so its events are found by that
// qid even though their task names differ. Newest first.
func TestFindByTaskQid(t *testing.T) {
	st := openDB(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for i, e := range []Event{
		{At: at, Kind: TaskCreated, Task: "feat", TaskID: taskID, Actor: Actor{Kind: User}},
		{At: at.Add(time.Second), Kind: TaskCreated, Task: "other", TaskID: otherID, Actor: Actor{Kind: User}},
		{At: at.Add(2 * time.Second), Kind: TaskRenamed, Task: "feat2", TaskID: taskID, Actor: Actor{Kind: User}},
	} {
		if err := Record(st, e); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	got, err := Find(st, "", "", "", taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Task != "feat2" || got[1].Task != "feat" {
		t.Errorf("events of %s = %+v, want feat2 then feat", taskID, got)
	}
	byName, err := Find(st, "", "feat", "", "")
	if err != nil || len(byName) != 1 {
		t.Errorf("events named feat = %+v (%v), want only the one before the rename", byName, err)
	}
	// A qid no event carries finds none, not every event.
	none, err := Find(st, "", "", "", qidtest.ID[qid.Task](9).Qid())
	if err != nil || len(none) != 0 {
		t.Errorf("events of a task with none = %+v (%v), want none", none, err)
	}
}

// Every filter given applies together: kind, task name, repo and task qid.
func TestFindAppliesEveryFilterTogether(t *testing.T) {
	st := openDB(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	user := Actor{Kind: User}
	for i, e := range []Event{
		{At: at, Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "backend", Actor: user}, // the match
		{At: at.Add(time.Second), Kind: WorktreeRemoved, Task: "feat", TaskID: taskID, Repo: "backend", Actor: user},
		{At: at.Add(2 * time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "frontend", Actor: user},
		{At: at.Add(3 * time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: otherID, Repo: "backend", Actor: user},
		{At: at.Add(4 * time.Second), Kind: WorktreeAdded, Task: "renamed", TaskID: taskID, Repo: "backend", Actor: user},
	} {
		if err := Record(st, e); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	got, err := Find(st, WorktreeAdded, "feat", "backend", taskID)
	if err != nil || len(got) != 1 || got[0].At != at {
		t.Errorf("Find(kind, task, repo, taskID) = %+v (%v), want only the first event", got, err)
	}
}
