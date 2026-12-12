package command

import (
	"os"
	"strings"
	"testing"
)

// An agent may resume or cancel only a run an agent of its own task
// started, and may never abandon one. The user's run, cut short, is left
// as it is; the agent's own parked run it resumes, still as itself.
func TestAnAgentCantResumeTheUsersRun(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "T", "--no-attach"); err != nil {
		t.Fatalf("wisp add T: %v\n%s", err, out)
	}
	agent := s.pane("T", "agent")
	users := killedAtStep2(t, s)
	id := s.query("SELECT display_id FROM workflow_run WHERE task = 'K'")
	before := s.query("SELECT state, owner_pid, epoch, cancel FROM workflow_run WHERE task = 'K'")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"workflow", "resume", id}, "agents can't resume that run: another caller started it; ask the user"},
		{[]string{"workflow", "cancel", id}, "agents can't cancel that run: another caller started it; ask the user"},
		{[]string{"workflow", "cancel", "--abandon", id}, "agents can't abandon a run: it leaves the work half done; ask the user"},
	} {
		out, err := s.asAgentIn(agent, s.home, nil, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if after := s.query("SELECT state, owner_pid, epoch, cancel FROM workflow_run WHERE task = 'K'"); after != before {
		t.Errorf("the user's run changed from %q to %q", before, after)
	}
	wantSteps(t, users, "step1", "step2")

	// The agent's own run parks at step4, past its pivot; the agent
	// resumes it, and it finishes as the agent.
	own := s.path("own")
	out, err := s.asAgentIn(agent, s.home, []string{"WISP_FAIL_ACTIVITY=test/steps/step4=conflict"}, "_test-run", "A", own)
	if err == nil || !strings.Contains(out, "test/steps parked at step4") {
		t.Fatalf("the agent's run: %v, want it parked at step4:\n%s", err, out)
	}
	ownID := s.query("SELECT display_id FROM workflow_run WHERE task = 'A'")
	if out, err := s.asAgentIn(agent, s.home, nil, "workflow", "resume", ownID); err != nil {
		t.Fatalf("the agent's resume of its own run: %v\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'A'"); got != "completed" {
		t.Errorf("the agent's run is %q, want completed", got)
	}
	wantSteps(t, own, steps...)
	if text := stepFiles(own)["step4"]; !strings.HasPrefix(text, "caller=agent task=qid::task:") {
		t.Errorf("step4 ran as %q, want the agent of T", text)
	}
}

// show follows a run another process runs until it ends; Ctrl-C stops
// watching, exits 0 and leaves the run alone.
func TestShowFollowsARunUntilItEnds(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.path("one"))
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	stopped := s.start(nil, "workflow", "show", id)
	stopped.waitForLine("state     running (pid ")
	stopped.signal(os.Interrupt)
	if out, code := stopped.wait(); code != 0 {
		t.Errorf("show stopped by Ctrl-C exited %d, want 0:\n%s", code, out)
	}

	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	os.Remove(pause)
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed:\n%s", code, out)
	}
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}

// show reads the run through wispd, never the store: it shows a run
// paused at a checked activity running, then completed once it goes on.
func TestWorkflowShowWatchesThroughWispd(t *testing.T) {
	s := newSandbox(t, "")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", s.path("one"))
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	s.cliEnv = []string{"WISP_FORBID_STORE=1"}
	show := s.start(nil, "workflow", "show", id)
	show.waitForLine("state     running (pid ")
	os.Remove(pause)
	out, code := show.wait()
	if code != 0 || !strings.Contains(out, "state     completed\n") || !strings.Contains(out, "4. step4  done\n") {
		t.Errorf("show exited %d, want 0 once the run completed:\n%s", code, out)
	}
	if list, _, code := s.wispSplit("list --all", s.home, nil, "", "workflow", "list", "--all"); code != 0 || !strings.Contains(list, id) {
		t.Errorf("workflow list --all exited %d, want the run:\n%s", code, list)
	}
	if out, code := w.wait(); code != 0 {
		t.Errorf("the run exited %d:\n%s", code, out)
	}
}

// cancel asks a run another process runs to cancel, and follows it until
// its owner has undone it.
func TestCancelAsksARunningRunAndFollowsIt(t *testing.T) {
	s := newSandbox(t, "")
	dir := s.path("one")
	w := s.start([]string{pauseAt("step2")}, "_test-run", "K", dir)
	pause := s.waitForPause()
	id := s.query("SELECT display_id FROM workflow_run")

	c := s.start(nil, "workflow", "cancel", id)
	c.waitForLine("wisp: asked run " + id + " to cancel")
	os.Remove(pause)
	out, code := c.wait()
	if code != 0 || !strings.Contains(out, "state     cancelled\n") {
		t.Errorf("cancel exited %d, want 0 once the run was cancelled:\n%s", code, out)
	}
	if out, code := w.wait(); code != 1 || !strings.Contains(out, "wisp: cancelled: test/steps of K undone") {
		t.Errorf("the run exited %d, want 1, cancelled:\n%s", code, out)
	}
	wantSteps(t, dir)
}
