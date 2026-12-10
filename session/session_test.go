package session

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/domain-session/snapshot"
	"wisp/gateway/sqlite"
	"wisp/task"
)

func setup(t *testing.T) (*sqlite.Store, *task.Worktree) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &task.Worktree{Name: "feat", Repo: "r", RepoName: "backend", Path: t.TempDir()}
	if err := task.Create(st, w); err != nil {
		t.Fatal(err)
	}
	return st, w
}

func TestSaveWritesOnlyWhenTheSnapshotChanged(t *testing.T) {
	st, w := setup(t)
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "claude", Layout: "l", Panes: []snapshot.Pane{{ID: "p", Dir: "/d"}}}}, Activity: time.Unix(5, 0)}
	if changed, err := Save(st, w.TaskID, snap); err != nil || !changed {
		t.Fatalf("first save = %v, %v", changed, err)
	}
	snap.Activity = time.Unix(9, 0)
	if changed, _ := Save(st, w.TaskID, snap); changed {
		t.Error("an activity-only change rewrote the snapshot")
	}
	got, err := Get(st, w.TaskID)
	if err != nil || got.Snapshot == nil || got.Snapshot.Windows[0].Name != "claude" || got.Stopped {
		t.Errorf("Get = %+v, %v", got, err)
	}
}

func TestStoppedOnlyWhenTheSameServerLostTheSession(t *testing.T) {
	st, w := setup(t)
	if _, err := Save(st, w.TaskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}

	// A new tmux server: the session died with the old one, not stopped.
	if err := MarkGone(st, map[string]bool{}, "200"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, w.TaskID); got.Stopped {
		t.Error("marked stopped after tmux restarted")
	}
	// The same server, session gone: stopped on purpose.
	if err := MarkGone(st, map[string]bool{}, "100"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, w.TaskID); !got.Stopped {
		t.Error("not marked stopped though the same server lost it")
	}
	// Running again clears it.
	if _, err := Save(st, w.TaskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, w.TaskID); got.Stopped {
		t.Error("still stopped after it ran again")
	}
}

// A session you renamed in tmux (prefix + $) still runs: it's found by its
// @ws_session, not by the name wisp gave it.
func TestARenamedSessionIsntStopped(t *testing.T) {
	st, w := setup(t)
	if _, err := Save(st, w.TaskID, snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "w"}}}); err != nil {
		t.Fatal(err)
	}
	if err := MarkGone(st, map[string]bool{w.TaskID: true}, "100"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, w.TaskID); got.Stopped {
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
