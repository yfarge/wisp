package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-session/pane"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
)

// A Claude started before the hooks has said nothing to ws: the 5-second
// check reads its conversation, for the picker, and records how to resume it.
func TestLearnAgentReadsTheConversationAndRecordsTheResume(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "a", RepoName: "backend", Repo: "r", Path: "/wt/a"}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid(), TmuxPane: "%1"}); err != nil {
		t.Fatal(err)
	}

	projects := t.TempDir()
	tr := filepath.Join(projects, "-wt-a", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte(`{"type":"ai-title","aiTitle":"Fix the flaky test"}
{"type":"user","message":{"role":"user","content":"why does it flake?"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"A race in setup."}]}}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	a := claude.Agent{PID: 42, SessionID: "s1", Cwd: "/wt/a"}
	statusreport.LearnAgent(st, pane.ID(fakePane(1)), w.TaskID.Qid(), a, projects, time.Now(), func(int) ([]string, string) {
		return []string{"claude", "--permission-mode=auto"}, "Mon Dec 7 10:00:00 2026"
	}, nil)

	info, _ := agent.Get(st, pane.ID(fakePane(1)))
	if info.SessionID != "s1" || info.TranscriptPath != tr || info.Title != "Fix the flaky test" ||
		info.LastPrompt != "why does it flake?" || info.LastReply != "A race in setup." {
		t.Errorf("agent = %+v", info)
	}
	var cmd, cwd, harness string
	var owner int
	if err := st.DB.QueryRow("SELECT resume_command, resume_cwd, owner_pid, harness FROM agent WHERE pane_id = ? AND ended_at IS NULL", fakePane(1)).
		Scan(&cmd, &cwd, &owner, &harness); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `"--resume","s1"`) || cwd != "/wt/a" || owner != 42 || harness != "claude" {
		t.Errorf("resume = %s in %s, owner %d, harness %s", cmd, cwd, owner, harness)
	}

	// Known already (the hooks told ws): nothing is read or changed.
	if err := os.WriteFile(tr, []byte(`{"type":"ai-title","aiTitle":"Something else"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	statusreport.LearnAgent(st, pane.ID(fakePane(1)), w.TaskID.Qid(), a, projects, time.Now(), func(int) ([]string, string) {
		t.Error("looked up the process of an agent ws knows")
		return nil, ""
	}, nil)
	if info, _ := agent.Get(st, pane.ID(fakePane(1))); info.Title != "Fix the flaky test" {
		t.Errorf("read again: %q", info.Title)
	}
}

// The hooks told ws the conversation, but nothing recorded how to resume
// it (Claude started before the hooks): the command is still recorded.
func TestLearnAgentRecordsTheResumeOfAKnownConversation(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "a", RepoName: "backend", Repo: "r", Path: "/wt/a"}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid(), TmuxPane: "%1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), w.TaskID.Qid(), "claude", agent.SourceStartup, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(st, pane.ID(fakePane(1)), agent.Info{SessionID: "s1", Title: "From the hooks"}); err != nil {
		t.Fatal(err)
	}

	statusreport.LearnAgent(st, pane.ID(fakePane(1)), w.TaskID.Qid(), claude.Agent{PID: 7, SessionID: "s1", Cwd: "/wt/a"}, t.TempDir(), time.Now(), func(int) ([]string, string) {
		return []string{"claude"}, "t0"
	}, nil)
	var cmd string
	if err := st.DB.QueryRow("SELECT COALESCE(resume_command, '') FROM agent WHERE pane_id = ? AND ended_at IS NULL", fakePane(1)).Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `"--resume","s1"`) {
		t.Errorf("resume = %q", cmd)
	}
	if info, _ := agent.Get(st, pane.ID(fakePane(1))); info.Title != "From the hooks" {
		t.Errorf("re-read a known conversation: %q", info.Title)
	}
}
