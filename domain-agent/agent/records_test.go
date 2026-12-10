package agent

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/gateway/sqlite"
)

// fixture holds a store with one task. The tests write the pane rows
// themselves: agent can't import the domains that normally do.
type fixture struct {
	st     *sqlite.Store
	taskID string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO tasks (id, tmux_name, folder) VALUES ('t1', 'feat', ?)`, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, taskID: "t1"}
}

func (f *fixture) register(t *testing.T, id, tmuxPane, window string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO panes (id, task_id, tmux_pane, window) VALUES (?, ?, ?, ?)`,
		id, f.taskID, tmuxPane, window); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) setStatus(t *testing.T, id, status string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`UPDATE panes SET status = ? WHERE id = ?`, status, id); err != nil {
		t.Fatal(err)
	}
}

func TestSaveKeepsWhatIsKnownAndFillsTheRest(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	at := time.Date(2026, 11, 19, 16, 10, 37, 0, time.UTC)
	if err := Save(f.st, "p1", Info{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at}); err != nil {
		t.Fatal(err)
	}
	// A later report without a title or recap keeps the old ones.
	if err := Save(f.st, "p1", Info{SessionID: "s1", LastPrompt: "why?", LastReply: "because"}); err != nil {
		t.Fatal(err)
	}
	got, err := Get(f.st, "p1")
	if err != nil {
		t.Fatal(err)
	}
	want := Info{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at, LastPrompt: "why?", LastReply: "because"}
	if got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
}

func TestListListsLivePanesWithAStatusAndTheirDetails(t *testing.T) {
	f := newFixture(t)
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")
	f.register(t, "gone", "%3", "@1")
	f.setStatus(t, "a", "working")
	f.setStatus(t, "gone", "done")
	if _, err := f.st.DB.Exec(`UPDATE panes SET tmux_pane = NULL WHERE id = 'gone'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`UPDATE panes SET reason = 'question', seen = 1, agent = 'claude',
		status_since = ? WHERE id = 'a'`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := Save(f.st, "a", Info{Title: "Fix it"}); err != nil {
		t.Fatal(err)
	}

	got, err := List(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "a" || got[0].Info.Title != "Fix it" || got[0].SessionID != f.taskID {
		t.Fatalf("List = %+v", got)
	}
	a := got[0]
	if a.Status != "working" || a.Reason != "question" || a.StatusSince.IsZero() || !a.Seen ||
		a.Window != "@1" || a.TmuxPane != "%1" || a.Agent != "claude" {
		t.Errorf("List[0] = %+v, want the pane's status, reason, since, seen, window, tmux pane and agent", a)
	}
}

func TestResumeRecordRoundTripAndClear(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	rec := Resume{Command: []string{"claude", "--resume", "S"}, Cwd: "/wt", OwnerPID: 42, OwnerStarted: "Mon Dec  7 09:00:00 2026"}
	if err := SetResume(f.st, "p1", rec); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, "p1", RestoreTried); err != nil {
		t.Fatal(err)
	}
	if err := SetResume(f.st, "p1", rec); err != nil { // re-recorded: the try succeeded
		t.Fatal(err)
	}
	got, err := GetResume(f.st, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Command) != 3 || got.Cwd != "/wt" || got.OwnerPID != 42 || got.OwnerStarted != rec.OwnerStarted || got.RestoreState != "" {
		t.Errorf("resume = %+v", got)
	}
	if err := SetResumeCwd(f.st, "p1", "/wt/sub"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, "p1"); got.Cwd != "/wt/sub" {
		t.Errorf("cwd = %q", got.Cwd)
	}
	if err := ClearResume(f.st, "p1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetResume(f.st, "p1"); got.Command != nil {
		t.Errorf("after clear = %+v", got)
	}
}

func TestRecordedListsTheLivePanesWithAnOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.register(t, "p2", "%2", "@1")
	if err := SetResume(f.st, "p1", Resume{Command: []string{"claude"}, OwnerPID: 7}); err != nil {
		t.Fatal(err)
	}
	got, err := Recorded(f.st)
	if err != nil || len(got) != 1 || got[0].PaneID != "p1" || got[0].TmuxPane != "%1" {
		t.Errorf("Recorded = %+v, %v", got, err)
	}
}

func TestMarkRestoreDropsTheDeadOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := SetResume(f.st, "p1", Resume{Command: []string{"claude", "--resume", "S"}, OwnerPID: 42, OwnerStarted: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := MarkRestore(f.st, "p1", RestoreTried); err != nil {
		t.Fatal(err)
	}
	got, _ := GetResume(f.st, "p1")
	if got.OwnerPID != 0 || got.OwnerStarted != "" || got.RestoreState != RestoreTried || len(got.Command) != 3 {
		t.Errorf("after MarkRestore = %+v, want the command kept, tried and no owner", got)
	}
}

func TestMoveResumeDirsMovesEachAgentsFolder(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "agent")
	f.register(t, "p2", "%2", "terminal")
	if err := SetResume(f.st, "p1", Resume{Command: []string{"claude"}, Cwd: "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := SetResume(f.st, "p2", Resume{Command: []string{"claude"}}); err != nil { // no folder
		t.Fatal(err)
	}
	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	if err := MoveResumeDirs(tx, f.taskID, func(cwd, paneID string) string {
		seen = append(seen, paneID)
		return "/new/" + paneID
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "p1" {
		t.Errorf("moved the folders of %v, want p1's only", seen)
	}
	if r, _ := GetResume(f.st, "p1"); r.Cwd != "/new/p1" {
		t.Errorf("p1's resume folder = %q", r.Cwd)
	}
	if r, _ := GetResume(f.st, "p2"); r.Cwd != "" {
		t.Errorf("p2's resume folder = %q, want none", r.Cwd)
	}
}
