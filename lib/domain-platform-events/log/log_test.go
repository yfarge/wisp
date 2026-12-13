package log

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/gateway/sqlite"
)

var (
	taskID  = qidtest.ID[qid.Task](1).Qid()
	otherID = qidtest.ID[qid.Task](2).Qid()
	paneID  = string(qidtest.ID[qid.Pane](1))
	runID   = qidtest.ID[qid.Run](1).Qid()
)

// openDB opens a store with wisp's schema.
func openDB(t *testing.T) *sql.DB {
	t.Helper()
	return openRealStore(t).DB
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

// testType is a type only these tests write. Its partition key is its
// payload's key.
const testType = "test.happened"

type testPayload struct {
	Key  string `json:"key"`
	Note string `json:"note,omitempty"`
}

func init() {
	Register(testType, func(p json.RawMessage) string {
		var t testPayload
		_ = json.Unmarshal(p, &t)
		return t.Key
	})
}

func openAt(t *testing.T, p string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Two writers, each in its own BEGIN IMMEDIATE transaction: the second
// waits for the first's commit, so it takes the next seq, even though its
// time, and so its id, is earlier (Decision 17).
func TestAppendTakesTheNextSeqInCommitOrder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wisp.db")
	a, b := openAt(t, p), openAt(t, p)
	early := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	late := early.Add(time.Second)

	txA, err := a.DB.Begin() // BEGIN IMMEDIATE, from the store's settings
	if err != nil {
		t.Fatal(err)
	}
	began := make(chan *sql.Tx)
	failed := make(chan error, 1)
	go func() {
		tx, err := b.DB.Begin() // waits for A's write lock
		if err != nil {
			failed <- err
			close(began)
			return
		}
		began <- tx
	}()
	idA, err := Append(txA, testType, testPayload{Key: "a"}, Source{Kind: User}, late)
	if err != nil {
		t.Fatal(err)
	}
	if err := txA.Commit(); err != nil {
		t.Fatal(err)
	}
	txB, ok := <-began
	if !ok {
		t.Fatal(<-failed)
	}
	idB, err := Append(txB, testType, testPayload{Key: "b"}, Source{Kind: User}, early)
	if err != nil {
		t.Fatal(err)
	}
	if err := txB.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := After(a.DB, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != idA || got[1].ID != idB || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("After(0) = %+v, want A at seq 1, then B at seq 2", got)
	}
	if string(idB) >= string(idA) {
		t.Errorf("B's id %s sorts after A's %s; the test needs it before", idB, idA)
	}
}

// After hands out events past a place, in seq order, a page at a time:
// what a consumer reads.
func TestAfterReturnsEventsInSeqOrder(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var ids []ID
	for i, key := range []string{"a", "b", "c"} {
		// Times run backwards, so only seq gives this order.
		id, err := Append(st.DB, testType, testPayload{Key: key, Note: "n"}, Source{Kind: Agent, AgentID: "qid::agent:x", RequestID: "r1"},
			at.Add(-time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	first, err := After(st.DB, 0, 2)
	if err != nil || len(first) != 2 || first[0].ID != ids[0] || first[1].ID != ids[1] {
		t.Fatalf("After(0, 2) = %+v (%v), want the first two", first, err)
	}
	rest, err := After(st.DB, first[1].Seq, 2)
	if err != nil || len(rest) != 1 || rest[0].ID != ids[2] {
		t.Fatalf("After(%d, 2) = %+v (%v), want the third", first[1].Seq, rest, err)
	}
	none, err := After(st.DB, rest[0].Seq, 2)
	if err != nil || len(none) != 0 {
		t.Errorf("After the last = %+v (%v), want none", none, err)
	}

	e := first[0]
	want := Envelope{ID: ids[0], Seq: 1, Type: testType, Schema: 1, PartitionKey: "a",
		Payload: json.RawMessage(`{"key":"a","note":"n"}`), ProducedAt: at,
		Source: Source{Kind: Agent, AgentID: "qid::agent:x", RequestID: "r1"}}
	if !reflect.DeepEqual(e, want) {
		t.Errorf("envelope = %+v, want %+v", e, want)
	}
	if _, err := qid.ParseOf[qid.Event](string(e.ID)); err != nil {
		t.Errorf("id %q: %v", e.ID, err)
	}
	var source string
	if err := st.DB.QueryRow("SELECT source FROM event WHERE seq = 1").Scan(&source); err != nil || source != `{"kind":"agent","agent_id":"qid::agent:x","request_id":"r1"}` {
		t.Errorf("stored source = %s (%v), want only the keys that have values", source, err)
	}
}

// Only a registered type is written, and its payload must be a JSON
// object.
func TestAnUnregisteredTypeIsRefused(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if _, err := Append(st.DB, "test.never_registered", testPayload{Key: "a"}, Source{Kind: User}, at); err == nil ||
		!strings.Contains(err.Error(), "test.never_registered") {
		t.Errorf("Append of an unregistered type: %v, want an error naming it", err)
	}
	if err := Record(st.DB, Event{Kind: "never_registered", Task: "feat", Actor: Actor{Kind: User}}); err == nil {
		t.Error("Record of an unregistered kind succeeded")
	}
	for _, p := range []any{"text", 3, []string{"a"}, nil} {
		if _, err := Append(st.DB, testType, p, Source{Kind: User}, at); err == nil {
			t.Errorf("Append(%#v) succeeded, want a payload that isn't an object refused", p)
		}
	}
	var n int
	if err := st.DB.QueryRow("SELECT count(*) FROM event").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d events written (%v), want none", n, err)
	}
}

func TestRegisterRefusesATypeTwice(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("registering test.happened again didn't panic")
		}
	}()
	Register(testType, func(json.RawMessage) string { return "" })
}

// Record still writes each of the 14 old kinds, as an envelope: the
// payload is the detail with the task, its id and the repo; the source is
// the actor and the run; the partition key is the task's id. Find reads
// them back as they were written.
func TestRecordStillWritesTheOldKinds(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	agentID := string(qidtest.ID[qid.Agent](1))
	by := Actor{Kind: Agent, Task: "other", TaskID: string(otherID), Pane: paneID, AgentID: agentID}
	kinds := []string{TaskCreated, WorktreeAdded, WorktreeRemoved, TaskArchived, TaskResumed, TaskRenamed, TaskRemoved,
		SetupFinished, AboutSet, DoneMarked, DoneCleared, HookBlocked, RouterError, Migrated}
	for i, kind := range kinds {
		e := Event{At: at.Add(time.Duration(i) * time.Second), Kind: kind, Task: "feat", TaskID: taskID, Repo: "backend",
			Actor: by, Detail: map[string]any{"n": float64(i)}, RunID: runID}
		if err := Record(st.DB, e); err != nil {
			t.Fatalf("Record(%s): %v", kind, err)
		}
	}
	rows, err := After(st.DB, 0, 100)
	if err != nil || len(rows) != len(kinds) {
		t.Fatalf("After = %d events (%v), want %d", len(rows), err, len(kinds))
	}
	wantSource := Source{Kind: Agent, AgentID: agentID, TaskID: string(otherID), Task: "other", Pane: paneID, RunID: string(runID)}
	for i, r := range rows {
		var payload map[string]any
		if err := json.Unmarshal(r.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		wantPayload := map[string]any{"n": float64(i), "task": "feat", "task_id": string(taskID), "repo": "backend"}
		if r.Type != kinds[i] || r.Seq != int64(i+1) || r.PartitionKey != string(taskID) || !reflect.DeepEqual(payload, wantPayload) ||
			r.Source != wantSource || !r.ProducedAt.Equal(at.Add(time.Duration(i)*time.Second)) {
			t.Errorf("%s: %+v, payload %v; want its type, seq %d, the task's partition key, payload %v and source %+v",
				kinds[i], r, payload, i+1, wantPayload, wantSource)
		}
	}

	for i, kind := range kinds {
		got, err := Find(st.DB, kind, "feat", "backend", taskID)
		if err != nil || len(got) != 1 {
			t.Fatalf("Find(%s) = %+v (%v), want one", kind, got, err)
		}
		g := got[0]
		// The actor reads back as before the envelope: its kind, task and
		// pane. The source has the rest.
		want := Event{At: at.Add(time.Duration(i) * time.Second), Kind: kind, Task: "feat", TaskID: taskID, Repo: "backend",
			Actor: Actor{Kind: Agent, Task: "other", Pane: paneID}, Detail: map[string]any{"n": float64(i)}, RunID: runID,
			ID: rows[i].ID, Seq: rows[i].Seq, Type: kind, Payload: rows[i].Payload, Source: wantSource}
		if kind == HookBlocked { // its writer names the repo in the detail too
			want.Detail["repo"] = "backend"
		}
		if !reflect.DeepEqual(g, want) {
			t.Errorf("Find(%s) = %+v, want %+v", kind, g, want)
		}
	}
}

// An old row's payload kept a detail that wasn't an object under
// "detail", and a router error may have no task: Find reads both.
func TestFindReadsWhatMigration22Kept(t *testing.T) {
	st := openRealStore(t)
	if _, err := st.DB.Exec(`INSERT INTO event (id, seq, type, partition_key, payload, produced_at, source) VALUES
		('qid::event:00000000-0000-7000-8000-000000000001', 1, 'about_set', '', '{"task":"feat","detail":"plain"}', 'yesterday', '{"kind":"user"}'),
		('qid::event:00000000-0000-7000-8000-000000000002', 2, 'router_error', '', '{"error":"x"}', '2026-12-08T10:00:00.000000000Z', '{"kind":"agent"}')`); err != nil {
		t.Fatal(err)
	}
	got, err := Find(st.DB, "", "", "", "")
	if err != nil || len(got) != 2 {
		t.Fatalf("Find = %+v (%v), want 2", got, err)
	}
	// Newest first, by produced_at as text: "yesterday" sorts after every stamp.
	if got[0].Kind != AboutSet || got[0].Task != "feat" || got[0].Detail["detail"] != "plain" || !got[0].At.IsZero() {
		t.Errorf("the plain detail = %+v, want feat's about_set with its text under detail, at the zero time", got[0])
	}
	if got[1].Kind != RouterError || got[1].Task != "" || got[1].Detail["error"] != "x" || got[1].Actor.Kind != Agent {
		t.Errorf("the router error = %+v, want no task and its detail", got[1])
	}
}
