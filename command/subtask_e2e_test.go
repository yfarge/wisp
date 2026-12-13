package command

import (
	"os"
	"strings"
	"testing"
)

// An agent's wisp add of a new task, from inside its task, makes a sub
// task of its own.
func TestAgentAddFromInsideATaskMakesASubTask(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	if out, err := s.asAgentIn(s.pane("P", "agent"), "", nil, "add", "C", "--repos", "backend", "--no-attach"); err != nil {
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

// An agent's task is the one its own process's pane belongs to, whatever
// its $TMUX_PANE says: A's agent with B's pane in $TMUX_PANE acts as A's.
func TestAnAgentsTaskIsItsPanesNotTMUX_PANEs(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	for _, args := range [][]string{{"add", "A", "--no-attach"}, {"add", "B", "--no-attach"}, {"about", "B", "B's line"}} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}
	if out, err := s.asAgentIn(s.pane("A", "agent"), "", []string{"TMUX_PANE=" + s.pane("B", "agent")}, "about", "x"); err != nil {
		t.Fatalf("A's agent's wisp about x: %v\n%s", err, out)
	}
	if got := s.aboutOf("A"); got != "x" {
		t.Errorf("A's about = %q, want x", got)
	}
	if got := s.aboutOf("B"); got != "B's line" {
		t.Errorf("B's about = %q, want B's line, as it was", got)
	}
}

// An agent that runs outside any pane has no task, whatever its $TMUX_PANE
// says, so it has no scope: it can't set a task's outcome line. It can
// still start a new task, which then has no parent.
func TestAnAgentOutsideAnyPaneHasNoScope(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "A", "--no-attach"); err != nil {
		t.Fatalf("wisp add A: %v\n%s", err, out)
	}
	const refusal = "agents can't set another task's outcome line: it belongs to that task's agents; ask the user"
	inA := "TMUX_PANE=" + s.pane("A", "agent")
	for _, env := range [][]string{asAgent(nil), asAgent([]string{inA})} {
		if out, err := s.wispWith(env, s.home, "about", "A", "x"); err == nil || !strings.Contains(out, refusal) {
			t.Errorf("%v wisp about A x from outside any pane: err = %v, want %q\n%s", env, err, refusal, out)
		}
	}
	if got := s.aboutOf("A"); got != "" {
		t.Errorf("A's about = %q, want none", got)
	}

	if out, err := s.wispWith(asAgent([]string{inA}), s.path("src/backend"), "add", "N", "--no-attach"); err != nil {
		t.Fatalf("wisp add N from outside any pane: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	var parent string
	if err := st.DB.QueryRow(`SELECT COALESCE(parent_id, '') FROM task WHERE name = 'N'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent != "" {
		t.Errorf("N's parent = %q, want none", parent)
	}
}

// P's agent, under a harness, removes its sub task C from inside C's
// session (its $TMUX_PANE is C's pane), so the remove hands its run off to
// a detached _run. That _run decides its caller from its environment
// alone, which ResumeEnv leaves without AI_AGENT: the hand-off finishes.
// (TestAnAgentsCommandFinishesAnInterruptedRunInItsChild is the _run whose
// parent, the agent's command, waits on it.)
func TestAnAgentsRemoveOfItsSubTaskHandsOffAndFinishes(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.pane("P", "agent")
	if out, err := s.asAgentIn(agent, "", nil, "add", "C", "--repos", "backend", "--no-attach"); err != nil {
		t.Fatalf("P's agent's wisp add C: %v\n%s", err, out)
	}
	s.attach("C")
	// A shell script named claude, which the claude adapter recognises,
	// runs wisp, as Claude runs its commands: env runs it after the
	// variables, and it runs the rest.
	harness := s.path("bin/claude")
	s.write("bin/claude", "#!/bin/sh\n\"$@\"\n")
	if err := os.Chmod(harness, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := s.asAgentIn(agent, "", []string{"TMUX_PANE=" + s.pane("C", "agent"), harness}, "remove", "C")
	if err != nil || !strings.Contains(out, "finishing in the background") {
		t.Fatalf("P's agent's wisp remove C: %v, want it handed off\n%s", err, out)
	}
	s.waitForDetached()
	if s.hasRecord(s.path("worktrees/C/backend")) || s.hasSession("C") {
		log, _ := os.ReadFile(s.path("state/wisp/logs/runs.log"))
		t.Errorf("C is still there; runs.log:\n%s", log)
	}
	got := s.events("task_removed", "C", "")
	if len(got) != 1 || got[0].Actor.Kind != "agent" || got[0].Actor.Task != "P" {
		t.Errorf("task_removed events for C = %+v, want one by P's agent", got)
	}
}
