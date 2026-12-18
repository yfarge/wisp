package report_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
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
	oldLayoutTask(t, st, w)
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
	oldLayoutTask(t, st, w)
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

// The 5-second check learns of a conversation it hasn't seen (an agent
// started before install-hooks, after /clear): the old one's title goes.
func TestTheCheckLearningAnotherConversationForgetsTheOldTitle(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "feat", Repo: "r", RepoName: "backend", Path: t.TempDir()}
	oldLayoutTask(t, st, w)
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), w.TaskID.Qid(), "claude", agent.SourceStartup, "A"); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(st, pane.ID(fakePane(1)), agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}

	noProc := func(int) ([]string, string) { return nil, "" }
	statusreport.LearnAgent(st, pane.ID(fakePane(1)), w.TaskID.Qid(), claude.Agent{SessionID: "B", Cwd: w.Path}, t.TempDir(), time.Now(), noProc, nil)
	if got, _ := agent.Get(st, pane.ID(fakePane(1))); got != (agent.Info{SessionID: "B"}) {
		t.Errorf("agent = %+v, want only B's id", got)
	}
}

// lastActivity reads each worktree's last_activity_at, by qualified name;
// "" when none.
func lastActivity(t *testing.T, st *sqlite.Store) map[string]string {
	t.Helper()
	all, err := task.List(st)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, w := range all {
		out[w.Qualified()] = ""
		if !w.LastActivity.IsZero() {
			out[w.Qualified()] = sqlite.Stamp(w.LastActivity)
		}
	}
	return out
}

// touchTask records activity in a task's worktrees, in one transaction
// (report.TouchTask), as wispd does for a hook or a pane seen.
func touchTask(st *sqlite.Store, taskID task.ID, at time.Time) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := statusreport.TouchTask(tx, taskID, at); err != nil {
		return err
	}
	return tx.Commit()
}

func TestTouchTaskTouchesOnlyItsMembers(t *testing.T) {
	st := openTestStore(t)
	a := taskWorktree(t, st, "backend", "cache-tab")
	b := &task.Worktree{Name: "cache-tab", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(a.Folder, "frontend")}
	if err := tasktest.Add(st, b, a.Folder); err != nil {
		t.Fatal(err)
	}
	taskWorktree(t, st, "backend", "fix-login")
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	if err := touchTask(st, a.TaskID, at); err != nil {
		t.Fatal(err)
	}
	if err := touchTask(st, a.TaskID, at.Add(-time.Hour)); err != nil { // an older report changes nothing
		t.Fatal(err)
	}
	want := map[string]string{"backend/cache-tab": sqlite.Stamp(at), "frontend/cache-tab": sqlite.Stamp(at), "backend/fix-login": ""}
	if got := lastActivity(t, st); !maps.Equal(got, want) {
		t.Errorf("last activity = %v, want %v", got, want)
	}
}

// A pane's session id that names no task, as for a session wisp didn't
// make, touches nothing and isn't an error.
func TestTouchTaskWithNoMembersChangesNothing(t *testing.T) {
	st := openTestStore(t)
	w := taskWorktree(t, st, "backend", "cache-tab")
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := touchTask(st, w.TaskID, at); err != nil {
		t.Fatal(err)
	}
	before := lastActivity(t, st)

	if err := touchTask(st, "no-such-session", at.Add(time.Hour)); err != nil {
		t.Errorf("touchTask of an unknown session = %v, want nil", err)
	}
	if after := lastActivity(t, st); !maps.Equal(after, before) {
		t.Errorf("last activity = %v, want it unchanged: %v", after, before)
	}
}

// Tags that are qids are the ids: resolving them reads nothing, so a
// closed store is enough.
func TestResolveTagsPassesQidsThroughWithoutAQuery(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	p := tmux.Pane{ID: "%5", WsSession: fakeTask(1), WsPane: fakePane(1)}
	if got, err := statusreport.ResolveTags(st.DB, p, setPaneTag, logf); err != nil || got != p {
		t.Errorf("resolveTags = %+v, %v; want %+v unchanged", got, err, p)
	}
}

// openTestStore opens an empty database that closes with the test.
func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string { return string(qidtest.ID[qid.Task](n)) }

func fakePane(n uint64) string { return string(qidtest.ID[qid.Pane](n)) }

// oldLayoutTask records w as a task of its own, with its session, as wisp
// import does (migrate.SaveOldLayout, which a domain's tests can't call).
// It fills in w.ID, TaskID, TaskName and Folder.
func oldLayoutTask(t *testing.T, st *sqlite.Store, w *task.Worktree) {
	t.Helper()
	tasktest.MustAddOldLayout(t, st, w)
	if _, err := session.Create(st.DB, w.TaskID.Qid(), w.Qualified()); err != nil {
		t.Fatal(err)
	}
}

// taskWorktree records repo's worktree in task name, in a folder of its
// own, as you (tasktest.Add).
func taskWorktree(t *testing.T, st *sqlite.Store, repo, name string) *task.Worktree {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tasks", name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
	return tasktest.MustAdd(t, st, w, dir)
}

// setPaneTag stands in for tmux's: these tests' tags are all qids, so
// nothing is retagged.
func setPaneTag(tmuxPane, id string) error {
	return fmt.Errorf("retagged %s as %s", tmuxPane, id)
}

// logf stands in for hook.log, which these tests don't read.
func logf(string, ...any) {}
