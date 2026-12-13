package turn

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// claim claims id in a transaction of its own, committed when commit is set.
func claim(t *testing.T, st *sqlite.Store, id string, commit bool) bool {
	t.Helper()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	ok, err := Claim(tx, id, "claude", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if commit {
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return ok
}

// An envelope's id is claimed once: the second claim finds it applied. A
// claim rolled back with what it went with leaves it unclaimed.
func TestAnEnvelopeIsClaimedOnce(t *testing.T) {
	st := openStore(t)
	const id = "0193b0c4-1d2e-7f00-8000-000000000001"
	if claim(t, st, id, false) != true {
		t.Fatal("the first claim found the id taken")
	}
	if done, err := Applied(st.DB, id); err != nil || done {
		t.Fatalf("after a rollback, Applied = %v, %v; want false", done, err)
	}
	if !claim(t, st, id, true) {
		t.Fatal("a claim after a rollback found the id taken")
	}
	if claim(t, st, id, true) {
		t.Error("the second claim took the id again")
	}
	if done, err := Applied(st.DB, id); err != nil || !done {
		t.Errorf("Applied = %v, %v; want true", done, err)
	}
}

// A turn's start and end are events, keyed by their agent, as of the
// hook's time.
func TestATurnsStartAndEndAreEvents(t *testing.T) {
	st := openStore(t)
	agentID := qidtest.ID[qid.Agent](1)
	paneID := qidtest.ID[qid.Pane](1)
	src := log.Source{Kind: "agent", AgentID: string(agentID), Pane: string(paneID)}
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	tr := Turn{AgentID: agentID, PaneID: paneID, SessionID: "C"}
	if err := Record(tx, Started, tr, src, at); err != nil {
		t.Fatal(err)
	}
	if err := Record(tx, Ended, tr, src, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := log.After(st.DB, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Type != Started || got[1].Type != Ended {
		t.Fatalf("events = %+v, want turn.started then turn.ended", got)
	}
	for i, e := range got {
		var p Turn
		if err := json.Unmarshal(e.Payload, &p); err != nil || p != tr {
			t.Errorf("event %d's payload = %s, want %+v", i, e.Payload, tr)
		}
		if e.PartitionKey != string(agentID) || e.Source != src || !e.ProducedAt.Equal(at.Add(time.Duration(i)*time.Second)) {
			t.Errorf("event %d: key %q, source %+v, at %v", i, e.PartitionKey, e.Source, e.ProducedAt)
		}
	}
}
