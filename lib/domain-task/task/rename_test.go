package task_test

import (
	"fmt"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-task/task"
)

// Rename writes only the task row: its worktrees are domain-worktree's,
// and the session's tmux name, the snapshot's pane folders and the resume
// folders are session's, snapshot's and agent's, each changed by the
// caller.
func TestRenameWritesOnlyTheTasksNameAndFolder(t *testing.T) {
	st := testStore(t)
	b := mustAdd(t, st, taskWorktree("backend", "cache-tab"), "/tmp/worktrees/cache-tab")
	mustAdd(t, st, taskWorktree("frontend", "cache-tab"), "/tmp/worktrees/cache-tab")
	paneID, agentID := string(qidtest.ID[qid.Pane](1)), string(qidtest.ID[qid.Agent](1))
	snap := fmt.Sprintf(`{"windows":[{"name":"backend:editor","panes":[{"id":%q,"dir":"/tmp/worktrees/cache-tab/backend/apps"}]}]}`, paneID)
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'cache-tab')`, b.TaskID, b.TaskID); err != nil {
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
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', '/tmp/worktrees/cache-tab', '2026-12-01T09:00:00.000000000Z')`,
		agentID, qid.Qid(agentID).DisplayID(), b.TaskID, paneID); err != nil {
		t.Fatal(err)
	}

	if err := task.Rename(st.DB, b.TaskID, "fix-login", "/tmp/worktrees/fix-login"); err != nil {
		t.Fatal(err)
	}
	if tk, err := task.GetTask(st, b.TaskID); err != nil || tk.Name != "fix-login" || tk.Folder != "/tmp/worktrees/fix-login" {
		t.Errorf("task = %+v, %v; want fix-login in /tmp/worktrees/fix-login", tk, err)
	}
	members, _ := task.Members(st, b.TaskID)
	for _, m := range members {
		if m.Name != "cache-tab" || m.Path != "/tmp/worktrees/cache-tab/"+m.RepoName || m.TaskName != "fix-login" {
			t.Errorf("after rename: %+v, want the worktree untouched in task fix-login", m)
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
	if tmuxName != "cache-tab" {
		t.Errorf("session tmux name = %q, want it untouched", tmuxName)
	}
	if err := st.DB.QueryRow("SELECT resume_cwd FROM agent WHERE id = ?", agentID).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	if cwd != "/tmp/worktrees/cache-tab" {
		t.Errorf("resume_cwd = %q, want it untouched", cwd)
	}
	if _, err := task.FindTask(st, "cache-tab"); err == nil {
		t.Error("the old name still resolves")
	}
}

func TestRenameConflictsListsEveryCollision(t *testing.T) {
	st := testStore(t)
	b := mustAdd(t, st, taskWorktree("backend", "cache-tab"), "/tmp/worktrees/cache-tab")
	f := mustAdd(t, st, taskWorktree("frontend", "cache-tab"), "/tmp/worktrees/cache-tab")
	mustAddOldLayout(t, st, newWorktree("frontend", "fix-login"))
	mustAdd(t, st, taskWorktree("tools", "move-docs"), "/tmp/worktrees/move-docs")

	members := []*task.Worktree{b, f}
	got := strings.Join(task.RenameConflicts(st, members, "fix-login", "fix-login"), "; ")
	if !strings.Contains(got, "frontend/fix-login") || strings.Contains(got, "backend/fix-login") {
		t.Errorf("conflicts for fix-login = %q", got)
	}
	// The short name collides too: backend/trim-logs would mean two worktrees.
	other := newWorktree("backend", "trim-logs")
	other.Repo = ""
	mustAddOldLayout(t, st, other)
	if got := task.RenameConflicts(st, members, "trim-logs", "trim-logs"); len(got) != 1 || !strings.Contains(got[0], "backend/trim-logs") {
		t.Errorf("conflicts for trim-logs = %v", got)
	}
	if got := task.RenameConflicts(st, members, "retry-sync", "retry-sync"); len(got) != 0 {
		t.Errorf("conflicts for a free name = %v", got)
	}
	// A lone worktree can't take a task's name: the bare name would mean the task.
	lone := mustAddOldLayout(t, st, newWorktree("backend", "x"))
	if got := task.RenameConflicts(st, []*task.Worktree{lone}, "move-docs", "backend/move-docs"); len(got) != 1 || !strings.Contains(got[0], "task") {
		t.Errorf("conflicts for a task's name = %v", got)
	}
}

func TestRenameConflictsSeesATaskNamedLikeTheBareName(t *testing.T) {
	st := testStore(t)
	// Its folder isn't its worktree, so it is a task.
	mustAdd(t, st, taskWorktree("backend", "move-docs"), "/tmp/worktrees/move-docs")
	lone := mustAddOldLayout(t, st, newWorktree("frontend", "x"))
	got := task.RenameConflicts(st, []*task.Worktree{lone}, "move-docs", "frontend/move-docs")
	if len(got) != 1 || got[0] != "a task called move-docs exists, and the bare name would mean it" {
		t.Errorf("conflicts = %v", got)
	}
	// An old-layout record called move-docs isn't a task: its one worktree is its folder.
	if _, err := st.DB.Exec("UPDATE task SET name = 'old-3' WHERE name = 'move-docs'"); err != nil {
		t.Fatal(err)
	}
	solo := mustAddOldLayout(t, st, newWorktree("tools", "y"))
	if _, err := st.DB.Exec("UPDATE task SET name = 'move-docs' WHERE id = ?", solo.TaskID); err != nil {
		t.Fatal(err)
	}
	if got := task.RenameConflicts(st, []*task.Worktree{lone}, "move-docs", "frontend/move-docs"); len(got) != 0 {
		t.Errorf("conflicts with an old-layout record called move-docs = %v, want none", got)
	}
}
