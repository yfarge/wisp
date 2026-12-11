package snapshot

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/sqlite"
)

// setup opens a store holding one session, and returns the store and that
// session's id.
func setup(t *testing.T) (*sqlite.Store, string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, err := session.Create(st.DB, string(qidtest.ID[qid.Task](1)), "backend/feat")
	if err != nil {
		t.Fatal(err)
	}
	return st, id
}

func stopped(t *testing.T, st *sqlite.Store, id string) bool {
	t.Helper()
	s, err := session.Get(st, id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Stopped
}

func TestGetIsNilWithoutASnapshot(t *testing.T) {
	st, id := setup(t)
	if got, err := Get(st, id); err != nil || got != nil {
		t.Errorf("Get = %+v, %v; want nil", got, err)
	}
	if got, err := Get(st, "none"); err != nil || got != nil {
		t.Errorf("Get of no session = %+v, %v; want nil", got, err)
	}
}

func TestSaveWritesOnlyWhenTheSnapshotChanged(t *testing.T) {
	st, id := setup(t)
	snap := Snapshot{Server: "100", Windows: []Window{{Name: "claude", Layout: "l", Panes: []Pane{{ID: string(qidtest.ID[qid.Pane](1)), Dir: "/d"}}}}, Activity: time.Unix(5, 0)}
	if changed, err := Save(st, id, snap); err != nil || !changed {
		t.Fatalf("first save = %v, %v", changed, err)
	}
	snap.Activity = time.Unix(9, 0)
	if changed, _ := Save(st, id, snap); changed {
		t.Error("an activity-only change rewrote the snapshot")
	}
	got, err := Get(st, id)
	if err != nil || got == nil || got.Windows[0].Name != "claude" || stopped(t, st, id) {
		t.Errorf("Get = %+v, %v", got, err)
	}
	all, err := All(st)
	if err != nil || len(all) != 1 || all[id].Windows[0].Name != "claude" {
		t.Errorf("All = %+v, %v", all, err)
	}
}

func TestSaveClearsStopped(t *testing.T) {
	st, id := setup(t)
	snap := Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}
	// A new snapshot clears it.
	if err := session.SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(st, id, snap); err != nil {
		t.Fatal(err)
	}
	if stopped(t, st, id) {
		t.Error("still stopped after a new snapshot")
	}
	// So does an unchanged one: the session runs.
	if err := session.SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if changed, err := Save(st, id, snap); err != nil || changed {
		t.Fatalf("saving the same snapshot = %v, %v; want no write", changed, err)
	}
	if stopped(t, st, id) {
		t.Error("still stopped after an unchanged snapshot")
	}
}

func TestStoppedOnlyWhenTheSameServerLostTheSession(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}

	// A new tmux server: the session died with the old one, not stopped.
	if err := MarkGone(st, map[string]bool{}, "200"); err != nil {
		t.Fatal(err)
	}
	if stopped(t, st, id) {
		t.Error("marked stopped after tmux restarted")
	}
	// The same server, session gone: stopped on purpose.
	if err := MarkGone(st, map[string]bool{}, "100"); err != nil {
		t.Fatal(err)
	}
	if !stopped(t, st, id) {
		t.Error("not marked stopped though the same server lost it")
	}
	// Running again clears it.
	if _, err := Save(st, id, Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if stopped(t, st, id) {
		t.Error("still stopped after it ran again")
	}
}

// A session you renamed in tmux (prefix + $) still runs: it's found by its
// @ws_session, not by the name wisp gave it.
func TestARenamedSessionIsntStopped(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if err := MarkGone(st, map[string]bool{id: true}, "100"); err != nil {
		t.Fatal(err)
	}
	if stopped(t, st, id) {
		t.Error("marked stopped while it runs under another name")
	}
}

// Sessions lost in an earlier crash that you didn't restore are no longer
// "the sessions running when tmux died" after the next one.
func TestLastDeadServerIsTheNewestOneThatIsntRunning(t *testing.T) {
	snaps := map[string]Snapshot{"a": {Server: "100"}, "b": {Server: "100"}, "c": {Server: "200"}}
	if got := LastDeadServer(snaps, "400"); got != "200" {
		t.Errorf("LastDeadServer = %q, want 200", got)
	}
	// While 200 still runs, the sessions 100 lost are the ones to restore.
	if got := LastDeadServer(snaps, "200"); got != "100" {
		t.Errorf("with 200 running, LastDeadServer = %q, want 100", got)
	}
	// Start times compare as numbers.
	if got := LastDeadServer(map[string]Snapshot{"a": {Server: "999"}, "b": {Server: "1000"}}, ""); got != "1000" {
		t.Errorf("LastDeadServer = %q, want 1000", got)
	}
}

// A server whose sessions were all stopped (archived) before it died still
// died last: an older crash's sessions stay lost.
func TestLastDeadServerCountsAServerWhoseSessionsWereStopped(t *testing.T) {
	st, older := setup(t)
	newer, err := session.Create(st.DB, string(qidtest.ID[qid.Task](2)), "backend/other")
	if err != nil {
		t.Fatal(err)
	}
	for id, server := range map[string]string{older: "100", newer: "200"} {
		if _, err := Save(st, id, Snapshot{Server: server}); err != nil {
			t.Fatal(err)
		}
	}
	if err := session.SetStopped(st.DB, newer, true); err != nil {
		t.Fatal(err)
	}
	snaps, err := All(st)
	if err != nil {
		t.Fatal(err)
	}
	if got := LastDeadServer(snaps, ""); got != "200" {
		t.Errorf("LastDeadServer = %q, want 200", got)
	}
}

func TestMoveDirsMovesEachPaneAndNamesWindowsAfresh(t *testing.T) {
	st, id := setup(t)
	agentPane, subPane, otherPane := string(qidtest.ID[qid.Pane](1)), string(qidtest.ID[qid.Pane](2)), string(qidtest.ID[qid.Pane](3))
	snap := Snapshot{Server: "1", Windows: []Window{
		{Name: "agent", Panes: []Pane{{ID: agentPane, Dir: "/old"}}},
		{Name: "terminal", Panes: []Pane{{ID: subPane, Dir: "/old/sub"}, {ID: otherPane, Dir: "/other"}}},
	}}
	if _, err := Save(st, id, snap); err != nil {
		t.Fatal(err)
	}
	move := func(dir string, agent bool) string {
		if agent {
			return dir + "@agent"
		}
		return dir + "@moved"
	}
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	agentPanes, err := MoveDirs(tx, id, move,
		func(w string) bool { return w == "agent" }, func(w string) string { return "repo:" + w })
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := Get(st, id)
	if err != nil || got == nil {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	w := got.Windows
	if w[0].Name != "repo:agent" || w[0].Panes[0].Dir != "/old@agent" ||
		w[1].Name != "repo:terminal" || w[1].Panes[0].Dir != "/old/sub@moved" || w[1].Panes[1].Dir != "/other@moved" {
		t.Errorf("windows after the move = %+v", w)
	}
	if !agentPanes[agentPane] || agentPanes[subPane] || agentPanes[otherPane] || len(agentPanes) != 3 {
		t.Errorf("agent panes = %v, want a only, of a, t and o", agentPanes)
	}
}

func TestMoveDirsKeepsNamesWithoutAWindowRename(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, Snapshot{Windows: []Window{{Name: "w", Panes: []Pane{{ID: string(qidtest.ID[qid.Pane](1)), Dir: "/old"}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveDirs(st.DB, id, func(dir string, agent bool) string {
		if agent {
			t.Error("a pane is an agent's with no agent windows")
		}
		return "/new"
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := Get(st, id)
	if w := got.Windows[0]; w.Name != "w" || w.Panes[0].Dir != "/new" {
		t.Errorf("window after the move = %+v", w)
	}
	// An unknown session fails the move, as the session it needs is missing.
	if _, err := MoveDirs(st.DB, "none", func(string, bool) string { return "" }, nil, nil); err == nil {
		t.Error("moving an unknown session's snapshot succeeded")
	}
}

func TestMoveDirsLeavesNoSnapshotAsNone(t *testing.T) {
	st, id := setup(t)
	agentPanes, err := MoveDirs(st.DB, id, func(string, bool) string {
		t.Error("moved a folder of a session with no snapshot")
		return ""
	}, func(string) bool { return true }, nil)
	if err != nil || len(agentPanes) != 0 {
		t.Fatalf("MoveDirs = %v, %v; want no panes", agentPanes, err)
	}
	if got, err := Get(st, id); err != nil || got != nil {
		t.Errorf("snapshot = %+v (%v), want none", got, err)
	}
}

// A session wisp doesn't know gets no snapshot, and that's no error.
func TestSaveOfAnUnknownSessionWritesNothing(t *testing.T) {
	st, _ := setup(t)
	if changed, err := Save(st, "none", Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}); err != nil || changed {
		t.Errorf("Save of an unknown session = %v, %v; want false, nil", changed, err)
	}
	all, err := All(st)
	if err != nil || len(all) != 0 {
		t.Errorf("snapshots after = %v, %v; want none", all, err)
	}
}

// A session removed while it's being saved (wisp rm, from another process)
// is either saved before it goes or not saved at all: Save reads it in the
// transaction it writes in.
func TestSaveRacingTheSessionsDeleteNeverFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ws.db")
	var stores []*sqlite.Store
	for range 2 {
		st, err := sqlite.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		stores = append(stores, st)
	}

	const rounds = 50
	for i := range rounds {
		id, err := session.Create(stores[0].DB, fmt.Sprintf("s%d", i), fmt.Sprintf("backend/s%d", i))
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var saveErr, deleteErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, saveErr = Save(stores[0], id, Snapshot{Server: "100", Windows: []Window{{Name: "w"}}})
		}()
		go func() {
			defer wg.Done()
			<-start
			deleteErr = session.Delete(stores[1].DB, id)
		}()
		close(start)
		wg.Wait()
		if saveErr != nil || deleteErr != nil {
			t.Fatalf("round %d: Save = %v, Delete = %v; want neither to fail", i, saveErr, deleteErr)
		}
	}
}

// A session removed after MarkGone read the sessions is passed over: there
// is nothing left to mark.
func TestMarkGoneSkipsASessionRemovedMeanwhile(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, Snapshot{Server: "100", Windows: []Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	sessions, err := session.All(st)
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := All(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Delete(st.DB, id); err != nil {
		t.Fatal(err)
	}
	if err := markGone(st.DB, sessions, snaps, map[string]bool{}, "100"); err != nil {
		t.Errorf("markGone with a session removed meanwhile = %v, want nil", err)
	}
}
