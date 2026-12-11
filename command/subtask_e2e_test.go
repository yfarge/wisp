package command

import "testing"

// An agent's wisp add of a new task, from inside its task, makes a sub
// task of its own.
func TestAgentAddFromInsideATaskMakesASubTask(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	if out, err := s.asAgentIn(s.pane("P", "agent"), nil, "add", "C", "--repos", "backend", "--no-attach"); err != nil {
		t.Fatalf("P's agent's wisp add C: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	var parent, p string
	if err := st.DB.QueryRow(`SELECT COALESCE(parent_id, ''), (SELECT id FROM task WHERE name = 'P') FROM task WHERE name = 'C'`).Scan(&parent, &p); err != nil {
		t.Fatal(err)
	}
	if parent != p {
		t.Errorf("C's parent = %q, want P's, %q", parent, p)
	}

	// C's worktree records P's agent as who added it: its task, and its
	// pane, which is in P's session.
	var kind, taskID, paneSession string
	var keys int
	if err := st.DB.QueryRow(`SELECT w.added_by ->> '$.kind', COALESCE(w.added_by ->> '$.task_id', ''),
		COALESCE((SELECT session_id FROM pane WHERE id = w.added_by ->> '$.pane'), ''),
		(SELECT COUNT(*) FROM json_each(w.added_by))
		FROM worktree w JOIN task_member m ON m.worktree_id = w.id JOIN task t ON t.id = m.task_id WHERE t.name = 'C'`).
		Scan(&kind, &taskID, &paneSession, &keys); err != nil {
		t.Fatal(err)
	}
	if kind != "agent" || taskID != p || paneSession != p || keys != 3 {
		t.Errorf("C's worktree's added_by: kind %q, task_id %q, pane in session %q, %d keys; want agent, P's id %q, a pane in P's session, 3 keys",
			kind, taskID, paneSession, keys, p)
	}
}
