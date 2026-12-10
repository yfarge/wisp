package task

import (
	"strings"
	"testing"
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

// Rename moves the task's own records; the session's tmux name, the
// snapshot's pane folders and the resume folders are session's, snapshot's
// and agent's, changed by the caller.
func TestRenameATaskMovesItsWorktreesNameAndFolder(t *testing.T) {
	st := testStore(t)
	b := taskWorktree("backend", "ENG-1")
	f := taskWorktree("frontend", "ENG-1")
	if _, err := CreateInTask(st.DB, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateInTask(st.DB, f, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	snap := `{"windows":[{"name":"backend:editor","panes":[{"id":"p1","dir":"/tmp/worktrees/ENG-1/backend/apps"}]}]}`
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'ENG-1')`, b.TaskID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, ?, '2026-12-01T09:00:00.000000000Z')`, b.TaskID, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO pane (id, task_id, session_id) VALUES ('p1', ?, ?)`, b.TaskID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO agent (id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES ('p1', ?, 'p1', 'claude', '["claude"]', '/tmp/worktrees/ENG-1', '2026-12-01T09:00:00.000000000Z')`, b.TaskID); err != nil {
		t.Fatal(err)
	}

	if err := Rename(st.DB, b.TaskID, "ENG-2", "ENG-2", "/tmp/worktrees/ENG-1", "/tmp/worktrees/ENG-2"); err != nil {
		t.Fatal(err)
	}
	members, _ := Members(st, b.TaskID)
	for _, m := range members {
		if m.Name != "ENG-2" || m.SessionName() != "ENG-2" || m.Folder != "/tmp/worktrees/ENG-2" ||
			m.Path != "/tmp/worktrees/ENG-2/"+m.RepoName {
			t.Errorf("after rename: %+v", m)
		}
	}
	var raw, tmuxName, cwd string
	if err := st.DB.QueryRow("SELECT layout FROM snapshot WHERE session_id = ?", b.TaskID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != snap {
		t.Errorf("snapshot = %s, want it untouched", raw)
	}
	if err := st.DB.QueryRow("SELECT tmux_name FROM session WHERE id = ?", b.TaskID).Scan(&tmuxName); err != nil {
		t.Fatal(err)
	}
	if tmuxName != "ENG-1" {
		t.Errorf("session tmux name = %q, want it untouched", tmuxName)
	}
	if err := st.DB.QueryRow("SELECT resume_cwd FROM agent WHERE id = 'p1'").Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	if cwd != "/tmp/worktrees/ENG-1" {
		t.Errorf("resume_cwd = %q, want it untouched", cwd)
	}
	if _, err := FindTask(st, "ENG-1"); err == nil {
		t.Error("the old name still resolves")
	}
}

func TestRenameALoneWorktree(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "a"))
	if err := Rename(st.DB, w.TaskID, "b", "backend/b", "/tmp/worktrees/backend/a", "/tmp/worktrees/backend/b"); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(st, "backend/b", "")
	if err != nil || got.SessionName() != "backend/b" || got.Path != "/tmp/worktrees/backend/b" || got.Folder != got.Path {
		t.Errorf("Resolve = %+v, %v", got, err)
	}
}

func TestRenameConflictsListsEveryCollision(t *testing.T) {
	st := testStore(t)
	b := taskWorktree("backend", "ENG-1")
	f := taskWorktree("frontend", "ENG-1")
	if _, err := CreateInTask(st.DB, b, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateInTask(st.DB, f, "/tmp/worktrees/ENG-1"); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, st, newWorktree("frontend", "ENG-2"))
	if _, err := CreateInTask(st.DB, taskWorktree("tools", "ENG-3"), "/tmp/worktrees/ENG-3"); err != nil {
		t.Fatal(err)
	}

	members := []*Worktree{b, f}
	got := strings.Join(RenameConflicts(st, members, "ENG-2", "ENG-2"), "; ")
	if !strings.Contains(got, "frontend/ENG-2") || strings.Contains(got, "backend/ENG-2") {
		t.Errorf("conflicts for ENG-2 = %q", got)
	}
	// The short name collides too: backend/ENG-5 would mean two worktrees.
	other := newWorktree("backend", "ENG-5")
	other.Repo = ""
	mustCreate(t, st, other)
	if got := RenameConflicts(st, members, "ENG-5", "ENG-5"); len(got) != 1 || !strings.Contains(got[0], "backend/ENG-5") {
		t.Errorf("conflicts for ENG-5 = %v", got)
	}
	if got := RenameConflicts(st, members, "ENG-4", "ENG-4"); len(got) != 0 {
		t.Errorf("conflicts for a free name = %v", got)
	}
	// A lone worktree can't take a task's name: the bare name would mean the task.
	lone := mustCreate(t, st, newWorktree("backend", "x"))
	if got := RenameConflicts(st, []*Worktree{lone}, "ENG-3", "backend/ENG-3"); len(got) != 1 || !strings.Contains(got[0], "task") {
		t.Errorf("conflicts for a task's name = %v", got)
	}
}

func TestRenameConflictsSeesATaskNamedLikeTheBareName(t *testing.T) {
	st := testStore(t)
	b := taskWorktree("backend", "ENG-3")
	if _, err := CreateInTask(st.DB, b, "/tmp/worktrees/ENG-3"); err != nil {
		t.Fatal(err)
	}
	// is_task says no; the folder isn't the worktree's, so it is a task.
	if _, err := st.DB.Exec("UPDATE task SET is_task = 0 WHERE id = ?", b.TaskID); err != nil {
		t.Fatal(err)
	}
	lone := mustCreate(t, st, newWorktree("frontend", "x"))
	got := RenameConflicts(st, []*Worktree{lone}, "ENG-3", "frontend/ENG-3")
	if len(got) != 1 || !strings.Contains(got[0], "a task called ENG-3 exists") {
		t.Errorf("conflicts = %v", got)
	}
}
