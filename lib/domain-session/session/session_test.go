package session

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
)

// setup opens a store holding one task row, and returns the store and that
// task's id.
func setup(t *testing.T) (*sqlite.Store, string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id := qid.NewDisplayID()
	if _, err := st.DB.Exec("INSERT INTO task (id, tmux_name, folder) VALUES (?, ?, ?)", id, "backend/feat", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return st, id
}

func TestSaveWritesOnlyWhenTheSnapshotChanged(t *testing.T) {
	st, taskID := setup(t)
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "claude", Layout: "l", Panes: []snapshot.Pane{{ID: "p", Dir: "/d"}}}}, Activity: time.Unix(5, 0)}
	if changed, err := Save(st, taskID, snap); err != nil || !changed {
		t.Fatalf("first save = %v, %v", changed, err)
	}
	snap.Activity = time.Unix(9, 0)
	if changed, _ := Save(st, taskID, snap); changed {
		t.Error("an activity-only change rewrote the snapshot")
	}
	got, err := Get(st, taskID)
	if err != nil || got.Snapshot == nil || got.Snapshot.Windows[0].Name != "claude" || got.Stopped {
		t.Errorf("Get = %+v, %v", got, err)
	}
}

func TestStoppedOnlyWhenTheSameServerLostTheSession(t *testing.T) {
	st, taskID := setup(t)
	if _, err := Save(st, taskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}

	// A new tmux server: the session died with the old one, not stopped.
	if err := MarkGone(st, map[string]bool{}, "200"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, taskID); got.Stopped {
		t.Error("marked stopped after tmux restarted")
	}
	// The same server, session gone: stopped on purpose.
	if err := MarkGone(st, map[string]bool{}, "100"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, taskID); !got.Stopped {
		t.Error("not marked stopped though the same server lost it")
	}
	// Running again clears it.
	if _, err := Save(st, taskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, taskID); got.Stopped {
		t.Error("still stopped after it ran again")
	}
}

// A session you renamed in tmux (prefix + $) still runs: it's found by its
// @ws_session, not by the name wisp gave it.
func TestARenamedSessionIsntStopped(t *testing.T) {
	st, taskID := setup(t)
	if _, err := Save(st, taskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if err := MarkGone(st, map[string]bool{taskID: true}, "100"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, taskID); got.Stopped {
		t.Error("marked stopped while it runs under another name")
	}
}

// Sessions lost in an earlier crash that you didn't restore are no longer
// "the sessions running when tmux died" after the next one.
func TestLastDeadServerIsTheNewestOneThatIsntRunning(t *testing.T) {
	row := func(server string, stopped bool) Row {
		return Row{Snapshot: &snapshot.Snapshot{Server: server}, Stopped: stopped}
	}
	rows := []Row{row("100", false), row("100", false), row("200", false), {}}
	if got := LastDeadServer(rows, "400"); got != "200" {
		t.Errorf("LastDeadServer = %q, want 200", got)
	}
	// While 200 still runs, the sessions 100 lost are the ones to restore.
	if got := LastDeadServer(rows, "200"); got != "100" {
		t.Errorf("with 200 running, LastDeadServer = %q, want 100", got)
	}
	// Start times compare as numbers.
	if got := LastDeadServer([]Row{row("999", false), row("1000", false)}, ""); got != "1000" {
		t.Errorf("LastDeadServer = %q, want 1000", got)
	}
}

// A server whose sessions were all stopped (archived) before it died still
// died last: an older crash's sessions stay lost.
func TestLastDeadServerCountsAServerWhoseSessionsWereStopped(t *testing.T) {
	rows := []Row{
		{Snapshot: &snapshot.Snapshot{Server: "100"}},
		{Snapshot: &snapshot.Snapshot{Server: "200"}, Stopped: true},
	}
	if got := LastDeadServer(rows, ""); got != "200" {
		t.Errorf("LastDeadServer = %q, want 200", got)
	}
}

func TestMoveSnapshotDirsMovesEachPaneAndNamesWindowsAfresh(t *testing.T) {
	st, id := setup(t)
	snap := snapshot.Snapshot{Server: "1", Windows: []snapshot.Window{
		{Name: "agent", Panes: []snapshot.Pane{{ID: "a", Dir: "/old"}}},
		{Name: "terminal", Panes: []snapshot.Pane{{ID: "t", Dir: "/old/sub"}, {ID: "o", Dir: "/other"}}},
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
	agentPanes, err := MoveSnapshotDirs(tx, id, move,
		func(w string) bool { return w == "agent" }, func(w string) string { return "repo:" + w })
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := Get(st, id)
	if err != nil || got.Snapshot == nil {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	w := got.Snapshot.Windows
	if w[0].Name != "repo:agent" || w[0].Panes[0].Dir != "/old@agent" ||
		w[1].Name != "repo:terminal" || w[1].Panes[0].Dir != "/old/sub@moved" || w[1].Panes[1].Dir != "/other@moved" {
		t.Errorf("windows after the move = %+v", w)
	}
	if !agentPanes["a"] || agentPanes["t"] || agentPanes["o"] || len(agentPanes) != 3 {
		t.Errorf("agent panes = %v, want a only, of a, t and o", agentPanes)
	}
}

func TestMoveSnapshotDirsKeepsNamesWithoutAWindowRename(t *testing.T) {
	st, id := setup(t)
	if _, err := Save(st, id, snapshot.Snapshot{Windows: []snapshot.Window{{Name: "w", Panes: []snapshot.Pane{{ID: "p", Dir: "/old"}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveSnapshotDirs(st.DB, id, func(dir string, agent bool) string {
		if agent {
			t.Error("a pane is an agent's with no agent windows")
		}
		return "/new"
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := Get(st, id)
	if w := got.Snapshot.Windows[0]; w.Name != "w" || w.Panes[0].Dir != "/new" {
		t.Errorf("window after the move = %+v", w)
	}
	// An unknown session fails the move, as the task row it needs is missing.
	other, _ := setup(t)
	if _, err := MoveSnapshotDirs(other.DB, "none", func(string, bool) string { return "" }, nil, nil); err == nil {
		t.Error("moving an unknown session's snapshot succeeded")
	}
}

func TestMoveSnapshotDirsLeavesNoSnapshotAsNone(t *testing.T) {
	st, id := setup(t)
	agentPanes, err := MoveSnapshotDirs(st.DB, id, func(string, bool) string {
		t.Error("moved a folder of a session with no snapshot")
		return ""
	}, func(string) bool { return true }, nil)
	if err != nil || len(agentPanes) != 0 {
		t.Fatalf("MoveSnapshotDirs = %v, %v; want no panes", agentPanes, err)
	}
	var snap *string
	if err := st.DB.QueryRow("SELECT snapshot FROM task WHERE id = ?", id).Scan(&snap); err != nil || snap != nil {
		t.Errorf("snapshot = %v (%v), want NULL", snap, err)
	}
}
