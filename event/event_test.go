package event

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestFindFiltersAndListsNewestFirst(t *testing.T) {
	st := openStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for i, e := range []Event{
		{At: at, Kind: TaskCreated, Task: "feat", TaskID: "t1", Actor: Actor{Kind: "user"}},
		{At: at.Add(time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: "t1", Repo: "backend", Actor: Actor{Kind: "user"}},
		{At: at.Add(2 * time.Second), Kind: WorktreeAdded, Task: "feat", TaskID: "t1", Repo: "frontend",
			Actor: Actor{Kind: "agent", Task: "other", Pane: "p1"}},
		{At: at.Add(3 * time.Second), Kind: TaskRenamed, Task: "feat2", TaskID: "t1",
			Actor: Actor{Kind: "user"}, Detail: map[string]any{"from": "feat", "to": "feat2"}},
	} {
		if err := Record(st, e); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}

	all, err := Find(st, "", "", "")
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

	added, err := Find(st, WorktreeAdded, "feat", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0].Repo != "frontend" {
		t.Fatalf("feat's worktree_added = %+v, want frontend then backend", added)
	}
	if want := (Actor{Kind: "agent", Task: "other", Pane: "p1"}); added[0].Actor != want {
		t.Errorf("actor = %+v, want %+v", added[0].Actor, want)
	}

	backend, err := Find(st, "", "", "backend")
	if err != nil {
		t.Fatal(err)
	}
	if len(backend) != 1 || backend[0].Kind != WorktreeAdded || backend[0].TaskID != "t1" {
		t.Errorf("backend's events = %+v, want its worktree_added", backend)
	}
}

func TestRecordStampsNowWhenNoTimeIsGiven(t *testing.T) {
	st := openStore(t)
	before := time.Now()
	if err := Record(st, Event{Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: "user"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st, TaskArchived, "", "")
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
	st := openStore(t)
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
	st := openStore(t)
	if err := Record(st, Event{Kind: RouterError, Actor: Actor{Kind: Agent}, Detail: map[string]any{"error": "x"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st, RouterError, "", "")
	if err != nil || len(got) != 1 || got[0].Task != "" {
		t.Errorf("events = %+v (%v), want one with no task", got, err)
	}
}
