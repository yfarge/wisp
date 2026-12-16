package e2e

import (
	"os"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-agent/agent"
	domainconv "wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/testkit"
)

// pauseResume is the failpoint that pauses a resume run at step.
func pauseResume(step string) string { return "WISP_FAIL_ACTIVITY=resume/" + step + "=pause" }

func TestResumeOfAGoneWorktreeIsNotFound(t *testing.T) {
	w := testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	// Recorded, but its folder was never made: as if it were deleted.
	recordTask(t, w, "A")
	failsSaying(t, w.Home, "the worktree of backend/A no longer exists", "resume", "A", "--no-attach")
}

// lost adds each task, with backend, and stops its session, as a tmux
// server that died would: each has a snapshot from server 100, the last
// to die, the first named the most recently active.
func (s *sandbox) lost(names ...string) {
	s.T.Helper()
	s.Repo("backend")
	for _, name := range names {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			s.T.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
		s.Tmux("kill-session", "-t", "="+name)
	}
	st := s.store()
	defer st.Close()
	at := time.Now()
	for i, name := range names {
		w, err := task.ResolveWorktree(st, "backend/"+name, "")
		if err != nil {
			s.T.Fatal(err)
		}
		snap := snapshot.Snapshot{Server: "100", Activity: at.Add(-time.Duration(i) * time.Minute),
			Windows: []snapshot.Window{{Name: "backend:terminal", Panes: []snapshot.Pane{{ID: pane.ID(fakePane(uint64(i + 1))), Dir: w.Path}}}}}
		if _, err := snapshot.Save(st, w.TaskID.Qid(), snap); err != nil {
			s.T.Fatal(err)
		}
	}
}

// A Ctrl-C while wisp resume --all restores its first task finishes that
// task, as a Ctrl-C of wisp resume does: its first step is its point of
// no return. The restore stops there, saying what it restored, and the
// next wisp resume --all restores only the task left.
func TestCtrlCDuringResumeAllStopsAfterTheCurrentTask(t *testing.T) {
	s := newSandbox(t, "")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.lost("feat", "other")

	w := s.start([]string{pauseResume("rebuild")}, "resume", "--all", "--no-attach")
	pause := s.waitForPause()
	w.signal(os.Interrupt) // wisp's own pid
	w.waitForLine("wisp: past the point of no return; finishing")
	os.Remove(pause)
	out, code := w.wait()

	if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp resume --all again to restore the rest") {
		t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
	}
	if !strings.Contains(out, "wisp: 1 session, 0 agents resumed") {
		t.Errorf("it said:\n%s\nwant what it restored, feat, before it stopped", out)
	}
	if !s.HasSession("feat") || s.HasSession("other") {
		t.Errorf("feat restored %v, other %v; want feat alone:\n%s", s.HasSession("feat"), s.HasSession("other"), out)
	}
	if got := s.query("SELECT group_concat(task || ' ' || state) FROM workflow_run WHERE workflow = 'resume'"); got != "feat completed" {
		t.Errorf("the resume runs are %q, want feat's alone, completed", got)
	}

	again, err := s.Wisp(s.Home, "resume", "--all", "--no-attach")
	if err != nil {
		t.Fatalf("wisp resume --all again: %v\n%s", err, again)
	}
	if !strings.Contains(again, "wisp: 1 session, 0 agents resumed") || !s.HasSession("other") {
		t.Errorf("the second resume --all said:\n%s\nwant other alone restored", again)
	}
	if got := s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'resume' AND task = 'feat'"); got != "1" {
		t.Errorf("feat has %s resume runs, want the first alone", got)
	}
}

// A resume holds its task while it runs, as every task command does: an
// archive of the task meanwhile is refused, busy, and doesn't stop the
// session the resume brings back.
func TestResumeAndArchiveOfOneTaskDontInterleave(t *testing.T) {
	s := newSandbox(t, "")
	s.lost("feat")

	w := s.start([]string{pauseResume("rebuild")}, "resume", "feat", "--no-attach")
	pause := s.waitForPause()
	out, err := s.Wisp(s.Home, "archive", "feat")
	if err == nil || !strings.Contains(out, "feat is busy: resume run") {
		t.Errorf("wisp archive during the resume: %v, want it busy:\n%s", err, out)
	}
	os.Remove(pause)
	if got, code := w.wait(); code != 0 {
		t.Fatalf("wisp resume exited %d:\n%s", code, got)
	}
	if !s.HasSession("feat") {
		t.Error("feat's session isn't running")
	}
	s.archivedWhole("feat", false)
}

// wispd watches each agent a resume resumed. One whose conversation is
// gone, so its resume exits at once, is marked failed, and its pane
// starts it fresh, without --resume.
func TestAResumedAgentIsWatchedByWispd(t *testing.T) {
	s := newSandbox(t, "[restore]\nallow = [\"fakeagent\"]\n")
	// The agent's resume fails at once, as a gone conversation's does; a
	// fresh one runs.
	s.Write("bin/fakeagent", "#!/bin/sh\nif [ \"$1\" = --resume ]; then echo resumed >> "+s.Path("argv")+"; exec sleep 1; fi\n"+
		"echo fresh >> "+s.Path("argv")+"\nexec sleep 600\n")
	if err := os.Chmod(s.Path("bin/fakeagent"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.Tmux("kill-session", "-t", "=feat")
	st := s.store()
	w, err := task.ResolveWorktree(st, "backend/feat", "")
	if err != nil {
		t.Fatal(err)
	}
	p := pane.ID(fakePane(1))
	snap := snapshot.Snapshot{Server: "100", Windows: []snapshot.Window{{Name: "agent", Panes: []snapshot.Pane{{ID: p, Dir: w.Path}}}}}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snap); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: p, SessionID: w.TaskID.Qid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, p, w.TaskID.Qid(), "fakeagent", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetResume(st, p, agent.Resume{Command: []string{s.Path("bin/fakeagent"), "--resume", "abc"}, Cwd: w.Path}); err != nil {
		t.Fatal(err)
	}
	if err := domainconv.New(st, p, agent.Info{SessionID: "abc"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	if out, err := s.Wisp(s.Home, "resume", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.WaitFor("the agent to start fresh", func() bool { return strings.Contains(s.argv(), "fresh") })
	if got := s.argv(); got != "resumed\nfresh\n" {
		t.Errorf("the agent ran %q, want its resume, then fresh", got)
	}
	if got := s.query("SELECT restore_state FROM agent WHERE pane_id = '" + string(p) + "' ORDER BY started_at DESC LIMIT 1"); got != "failed" {
		t.Errorf("the agent's restore is %q, want failed", got)
	}
}

// Two tasks' panes on one conversation: wisp resume --all restores each
// task in a run of its own, most recently active first, so the pane of
// the task restored first resumes it, and is live by the next task's
// turn; the later task's pane starts fresh, though you used it last
// (Decision 40, ruled as F6's consequence).
func TestResumeAllGivesASharedConversationToTheTaskRestoredFirst(t *testing.T) {
	s := newSandbox(t, "[restore]\nallow = [\"fakeagent\"]\n")
	t.Setenv("WISP_TMUX_SOCKET", s.Sock)
	s.Write("bin/fakeagent", "#!/bin/sh\necho \"${2:-fresh} $(basename \"$(dirname \"$PWD\")\")\" >> "+s.Path("argv")+"\nexec sleep 600\n")
	if err := os.Chmod(s.Path("bin/fakeagent"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.lost("a", "b") // a is the most recently active
	st := s.store()
	for i, name := range []string{"a", "b"} {
		w, err := task.ResolveWorktree(st, "backend/"+name, "")
		if err != nil {
			t.Fatal(err)
		}
		p := pane.ID(fakePane(uint64(i + 1)))
		if err := pane.Register(st, pane.Pane{ID: p, SessionID: w.TaskID.Qid()}); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Start(st, p, w.TaskID.Qid(), "fakeagent", agent.SourceStartup, ""); err != nil {
			t.Fatal(err)
		}
		if err := agent.SetResume(st, p, agent.Resume{Command: []string{s.Path("bin/fakeagent"), "--resume", "c"}, Cwd: w.Path}); err != nil {
			t.Fatal(err)
		}
		if err := domainconv.New(st, p, agent.Info{SessionID: "c"}); err != nil {
			t.Fatal(err)
		}
		// b's pane is used after a's: you used it last.
		if _, err := status.Set(st, status.Change{PaneID: p, Status: status.Working, Source: status.SourceHook}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond) // distinct times: the second is used last
	}
	st.Close()

	out, err := s.Wisp(s.Home, "resume", "--all", "--no-attach")
	if err != nil {
		t.Fatalf("wisp resume --all: %v\n%s", err, out)
	}
	if !strings.Contains(out, "2 sessions, 1 agent resumed, 1 started fresh") || !strings.Contains(out, "another pane has its conversation") {
		t.Errorf("resume --all said:\n%s\nwant one resumed, one fresh as another pane has its conversation", out)
	}
	s.WaitFor("both agents to start", func() bool { return strings.Count(s.argv(), "\n") == 2 })
	if got := s.argv(); !strings.Contains(got, "c a\n") || !strings.Contains(got, "fresh b\n") {
		t.Errorf("the agents ran %q, want a's resuming c and b's fresh", got)
	}
}
