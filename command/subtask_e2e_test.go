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
}
