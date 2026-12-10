package task_test

import (
	"fmt"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-task/task"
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
		if got := task.MovePath(c.p, "/wt/ENG-1", "/wt/ENG-2"); got != c.want {
			t.Errorf("MovePath(%q) = %q, want %q", c.p, got, c.want)
		}
	}
}

// Rename writes only the task row: its worktrees are domain-worktree's,
// and the session's tmux name, the snapshot's pane folders and the resume
// folders are session's, snapshot's and agent's, each changed by the
// caller.
func TestRenameWritesOnlyTheTasksNameAndFolder(t *testing.T) {
	st := testStore(t)
	b := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	mustAdd(t, st, taskWorktree("frontend", "ENG-1"), "/tmp/worktrees/ENG-1")
	paneID, agentID := string(qidtest.ID[qid.Pane](1)), string(qidtest.ID[qid.Agent](1))
	snap := fmt.Sprintf(`{"windows":[{"name":"backend:editor","panes":[{"id":%q,"dir":"/tmp/worktrees/ENG-1/backend/apps"}]}]}`, paneID)
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'ENG-1')`, b.TaskID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, ?, '2026-12-01T09:00:00.000000000Z')`, b.TaskID, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, '2026-12-01T09:00:00.000000000Z')`,
		paneID, qid.Qid(paneID).DisplayID(), b.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', '/tmp/worktrees/ENG-1', '2026-12-01T09:00:00.000000000Z')`,
		agentID, qid.Qid(agentID).DisplayID(), b.TaskID, paneID); err != nil {
		t.Fatal(err)
	}

	if err := task.Rename(st.DB, b.TaskID, "ENG-2", "/tmp/worktrees/ENG-2"); err != nil {
		t.Fatal(err)
	}
	if tk, err := task.GetTask(st, b.TaskID); err != nil || tk.Name != "ENG-2" || tk.Folder != "/tmp/worktrees/ENG-2" {
		t.Errorf("task = %+v, %v; want ENG-2 in /tmp/worktrees/ENG-2", tk, err)
	}
	members, _ := task.Members(st, b.TaskID)
	for _, m := range members {
		if m.Name != "ENG-1" || m.Path != "/tmp/worktrees/ENG-1/"+m.RepoName || m.TaskName != "ENG-2" {
			t.Errorf("after rename: %+v, want the worktree untouched in task ENG-2", m)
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
	if err := st.DB.QueryRow("SELECT resume_cwd FROM agent WHERE id = ?", agentID).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	if cwd != "/tmp/worktrees/ENG-1" {
		t.Errorf("resume_cwd = %q, want it untouched", cwd)
	}
	if _, err := task.FindTask(st, "ENG-1"); err == nil {
		t.Error("the old name still resolves")
	}
}

func TestRenameConflictsListsEveryCollision(t *testing.T) {
	st := testStore(t)
	b := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")
	f := mustAdd(t, st, taskWorktree("frontend", "ENG-1"), "/tmp/worktrees/ENG-1")
	mustAddOldLayout(t, st, newWorktree("frontend", "ENG-2"))
	mustAdd(t, st, taskWorktree("tools", "ENG-3"), "/tmp/worktrees/ENG-3")

	members := []*task.Worktree{b, f}
	got := strings.Join(task.RenameConflicts(st, members, "ENG-2", "ENG-2"), "; ")
	if !strings.Contains(got, "frontend/ENG-2") || strings.Contains(got, "backend/ENG-2") {
		t.Errorf("conflicts for ENG-2 = %q", got)
	}
	// The short name collides too: backend/ENG-5 would mean two worktrees.
	other := newWorktree("backend", "ENG-5")
	other.Repo = ""
	mustAddOldLayout(t, st, other)
	if got := task.RenameConflicts(st, members, "ENG-5", "ENG-5"); len(got) != 1 || !strings.Contains(got[0], "backend/ENG-5") {
		t.Errorf("conflicts for ENG-5 = %v", got)
	}
	if got := task.RenameConflicts(st, members, "ENG-4", "ENG-4"); len(got) != 0 {
		t.Errorf("conflicts for a free name = %v", got)
	}
	// A lone worktree can't take a task's name: the bare name would mean the task.
	lone := mustAddOldLayout(t, st, newWorktree("backend", "x"))
	if got := task.RenameConflicts(st, []*task.Worktree{lone}, "ENG-3", "backend/ENG-3"); len(got) != 1 || !strings.Contains(got[0], "task") {
		t.Errorf("conflicts for a task's name = %v", got)
	}
}

func TestRenameConflictsSeesATaskNamedLikeTheBareName(t *testing.T) {
	st := testStore(t)
	// Its folder isn't its worktree, so it is a task.
	mustAdd(t, st, taskWorktree("backend", "ENG-3"), "/tmp/worktrees/ENG-3")
	lone := mustAddOldLayout(t, st, newWorktree("frontend", "x"))
	got := task.RenameConflicts(st, []*task.Worktree{lone}, "ENG-3", "frontend/ENG-3")
	if len(got) != 1 || got[0] != "a task called ENG-3 exists, and the bare name would mean it" {
		t.Errorf("conflicts = %v", got)
	}
	// An old-layout record called ENG-3 isn't a task: its one worktree is its folder.
	if _, err := st.DB.Exec("UPDATE task SET name = 'old-3' WHERE name = 'ENG-3'"); err != nil {
		t.Fatal(err)
	}
	solo := mustAddOldLayout(t, st, newWorktree("tools", "y"))
	if _, err := st.DB.Exec("UPDATE task SET name = 'ENG-3' WHERE id = ?", solo.TaskID); err != nil {
		t.Fatal(err)
	}
	if got := task.RenameConflicts(st, []*task.Worktree{lone}, "ENG-3", "frontend/ENG-3"); len(got) != 0 {
		t.Errorf("conflicts with an old-layout record called ENG-3 = %v, want none", got)
	}
}
