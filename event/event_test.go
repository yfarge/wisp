package event

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/gateway/sqlite"
)

// These run the wrappers against the real schema from sqlite.Open, so the
// moved log can't drift from the events table unnoticed.
func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestWrappersRoundTripEveryFieldThroughTheRealSchema(t *testing.T) {
	st := openStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	full := Event{
		At: at, Kind: WorktreeAdded, Task: "feat", TaskID: "t1", Repo: "backend",
		Actor:  Actor{Kind: Agent, Task: "other", Pane: "p1"},
		Detail: map[string]any{"from": "a", "to": "b"},
	}
	if err := Record(st, full); err != nil {
		t.Fatal(err)
	}
	bare := Event{At: at.Add(time.Second), Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: User}}
	if err := RecordIn(st.DB, bare); err != nil {
		t.Fatal(err)
	}
	routerErr := Event{At: at.Add(2 * time.Second), Kind: RouterError, Actor: Actor{Kind: Agent}, Detail: map[string]any{"error": "x"}}
	if err := Record(st, routerErr); err != nil {
		t.Fatal(err)
	}

	got, err := Find(st, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Kind != RouterError || got[1].Kind != TaskArchived || got[2].Kind != WorktreeAdded {
		t.Fatalf("events = %+v, want router_error, task_archived, worktree_added", got)
	}
	g := got[2]
	if !g.At.Equal(at) || g.Kind != full.Kind || g.Task != "feat" || g.TaskID != "t1" || g.Repo != "backend" || g.Actor != full.Actor {
		t.Errorf("full event = %+v, want %+v", g, full)
	}
	if g.Detail["from"] != "a" || g.Detail["to"] != "b" {
		t.Errorf("detail = %v, want from a to b", g.Detail)
	}
	b := got[1]
	if !b.At.Equal(bare.At) || b.TaskID != "" || b.Repo != "" || b.Actor != bare.Actor || b.Detail != nil {
		t.Errorf("bare event = %+v, want empty optional fields and no detail", b)
	}
	r := got[0]
	if !r.At.Equal(routerErr.At) || r.Task != "" || r.Actor != routerErr.Actor || r.Detail["error"] != "x" {
		t.Errorf("router error = %+v, want no task and its detail", r)
	}
}
