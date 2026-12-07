package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"wisp/restore"
)

func TestMovePathOnlyMovesWhatIsInsideTheFolder(t *testing.T) {
	cases := []struct{ p, want string }{
		{"/wt/ENG-1", "/wt/ENG-2"},
		{"/wt/ENG-1/backend/apps", "/wt/ENG-2/backend/apps"},
		{"/wt/ENG-10/backend", "/wt/ENG-10/backend"}, // a sibling sharing the prefix
		{"/elsewhere", "/elsewhere"},
		{"", ""},
	}
	for _, c := range cases {
		if got := MovePath(c.p, "/wt/ENG-1", "/wt/ENG-2"); got != c.want {
			t.Errorf("MovePath(%q) = %q, want %q", c.p, got, c.want)
		}
	}
}

func TestRenameATaskMovesEveryRecordAndPath(t *testing.T) {
	st := testStore(t)
	b := taskWorkspace("backend", "ENG-1")
	f := taskWorkspace("frontend", "ENG-1")
	CreateInTask(st, b, "/tmp/worktrees/ENG-1")
	CreateInTask(st, f, "/tmp/worktrees/ENG-1")
	snap, _ := json.Marshal(restore.Snapshot{Windows: []restore.Window{{Name: "backend:editor", Panes: []restore.Pane{
		{ID: "p1", Dir: "/tmp/worktrees/ENG-1/backend/apps"}, {ID: "p2", Dir: "/tmp/other"}}}}})
	st.DB.Exec("UPDATE sessions SET snapshot = ? WHERE id = ?", string(snap), b.SessionID)
	st.DB.Exec(`INSERT INTO panes (id, session_id, resume_command, resume_cwd) VALUES ('p1', ?, '["claude"]', '/tmp/worktrees/ENG-1')`, b.SessionID)

	if err := Rename(st, b.SessionID, "ENG-2", "ENG-2", "/tmp/worktrees/ENG-1", "/tmp/worktrees/ENG-2"); err != nil {
		t.Fatal(err)
	}
	members, _ := SessionWorkspaces(st, b.SessionID)
	for _, m := range members {
		if m.Name != "ENG-2" || m.SessionName() != "ENG-2" || m.Folder != "/tmp/worktrees/ENG-2" ||
			m.WorktreePath != "/tmp/worktrees/ENG-2/"+m.RepoName {
			t.Errorf("after rename: %+v", m)
		}
	}
	var raw, cwd string
	st.DB.QueryRow("SELECT snapshot FROM sessions WHERE id = ?", b.SessionID).Scan(&raw)
	if !strings.Contains(raw, `"/tmp/worktrees/ENG-2/backend/apps"`) || !strings.Contains(raw, `"/tmp/other"`) {
		t.Errorf("snapshot = %s", raw)
	}
	st.DB.QueryRow("SELECT resume_cwd FROM panes WHERE id = 'p1'").Scan(&cwd)
	if cwd != "/tmp/worktrees/ENG-2" {
		t.Errorf("resume_cwd = %q", cwd)
	}
	if _, err := ResolveSession(st, "ENG-1", ""); err == nil {
		t.Error("the old name still resolves")
	}
}

func TestRenameALoneWorkspace(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "a"))
	if err := Rename(st, w.SessionID, "b", "backend/b", "/tmp/worktrees/backend/a", "/tmp/worktrees/backend/b"); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(st, "backend/b", "")
	if err != nil || got.SessionName() != "backend/b" || got.WorktreePath != "/tmp/worktrees/backend/b" || got.Folder != got.WorktreePath {
		t.Errorf("Resolve = %+v, %v", got, err)
	}
}

func TestRenameConflictsListsEveryCollision(t *testing.T) {
	st := testStore(t)
	b := taskWorkspace("backend", "ENG-1")
	f := taskWorkspace("frontend", "ENG-1")
	CreateInTask(st, b, "/tmp/worktrees/ENG-1")
	CreateInTask(st, f, "/tmp/worktrees/ENG-1")
	mustCreate(t, st, newWorkspace("frontend", "ENG-2"))
	CreateInTask(st, taskWorkspace("tools", "ENG-3"), "/tmp/worktrees/ENG-3")

	members := []*Workspace{b, f}
	got := strings.Join(RenameConflicts(st, members, "ENG-2", "ENG-2"), "; ")
	if !strings.Contains(got, "frontend/ENG-2") || strings.Contains(got, "backend/ENG-2") {
		t.Errorf("conflicts for ENG-2 = %q", got)
	}
	// The short name collides too: backend/ENG-5 would mean two workspaces.
	other := newWorkspace("backend", "ENG-5")
	other.Repo = ""
	mustCreate(t, st, other)
	if got := RenameConflicts(st, members, "ENG-5", "ENG-5"); len(got) != 1 || !strings.Contains(got[0], "backend/ENG-5") {
		t.Errorf("conflicts for ENG-5 = %v", got)
	}
	if got := RenameConflicts(st, members, "ENG-4", "ENG-4"); len(got) != 0 {
		t.Errorf("conflicts for a free name = %v", got)
	}
	// A lone workspace can't take a task's name: the bare name would mean the task.
	lone := mustCreate(t, st, newWorkspace("backend", "x"))
	if got := RenameConflicts(st, []*Workspace{lone}, "ENG-3", "backend/ENG-3"); len(got) != 1 || !strings.Contains(got[0], "task") {
		t.Errorf("conflicts for a task's name = %v", got)
	}
}
