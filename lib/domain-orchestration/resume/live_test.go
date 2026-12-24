package resume_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	domainconv "wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// twoConversations is a store where the agent of pane restoring, in a
// session being restored, and the running agent of pane running, at tmux's
// %5 in another session, are in one conversation, c. The running agent is
// working. It returns the store, the restoring pane and the running pane's
// worktree.
func twoConversations(t *testing.T) (st *sqlite.Store, restoring string, w *task.Worktree) {
	t.Helper()
	logged = nil
	st = openTestStore(t)
	s1, s2 := fakeTask(1), fakeTask(2)
	for _, id := range []string{s1, s2} {
		if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, '/w', ?)", id, displayOf(id), "t"+displayOf(id), sqlite.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES (?, ?, ?)", id, id, "t"+displayOf(id)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []struct{ id, session, tmuxPane string }{{fakePane(1), s1, ""}, {fakePane(2), s2, "%5"}} {
		if err := pane.Register(st, pane.Pane{ID: pane.ID(p.id), SessionID: qid.Qid(p.session), TmuxPane: p.tmuxPane}); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Start(st, pane.ID(p.id), qid.Qid(p.session), "claude", agent.SourceStartup, ""); err != nil {
			t.Fatal(err)
		}
		if err := agent.SetResume(st, pane.ID(p.id), agent.Resume{Command: []string{"claude", "--resume", "c"}}); err != nil {
			t.Fatal(err)
		}
		if err := domainconv.New(st, pane.ID(p.id), agent.Info{SessionID: "c"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := status.Set(st, status.Change{PaneID: pane.ID(fakePane(2)), Status: status.Working, Source: status.SourceHook}); err != nil {
		t.Fatal(err)
	}
	return st, fakePane(1), &task.Worktree{TaskID: task.ID(s2)}
}

// fakeTmuxPanes stands in for tmux's pane list, a fresh copy each time.
func fakeTmuxPanes(t *testing.T, panes []tmux.Pane, err error) {
	t.Helper()
	old := listPanes
	listPanes = func() ([]tmux.Pane, error) { return slices.Clone(panes), err }
	t.Cleanup(func() { listPanes = old })
}

// runningAgentIsLive reports whether resume's Records and LiveTest, as wisp
// migrate's plan reads statuses with it, both take the running agent for
// live: restoring's record is then a duplicate, and the running pane's
// worktree has an agent working.
func runningAgentIsLive(t *testing.T, st *sqlite.Store, restoring string, w *task.Worktree) (bool, bool) {
	t.Helper()
	recs := resumeDeps(st, resume.Config{}).Records([]string{fakeTask(1)})
	if recs[restoring] == nil {
		t.Fatalf("Records has no record of %s", restoring)
	}
	isLive := resumeDeps(st, resume.Config{}).LiveTest()
	panes, err := status.SessionPanes(st, w.TaskID.Qid())
	if err != nil {
		t.Fatal(err)
	}
	working := false
	for _, p := range panes {
		working = working || (p.Status == status.Working && isLive(agent.Resume{PaneID: p.ID, TmuxPane: p.TmuxPane}))
	}
	return recs[restoring].Duplicate, working
}

// A transcript path saved under the wrong project folder doesn't lose the
// conversation: it's gone only when no project folder has it.
func TestRecordsFindATranscriptSavedUnderTheWrongFolder(t *testing.T) {
	st, restoring, _ := twoConversations(t)
	fakeTmuxPanes(t, nil, nil)
	projects := t.TempDir()
	if err := domainconv.New(st, pane.ID(restoring), agent.Info{SessionID: "c", TranscriptPath: filepath.Join(projects, "-w-backend", "c.jsonl")}); err != nil {
		t.Fatal(err)
	}
	gone := func() bool {
		return resumeDeps(st, resume.Config{}).Records([]string{fakeTask(1)})[restoring].TranscriptGone
	}
	if !gone() {
		t.Error("no folder has the transcript, and it isn't gone")
	}
	if err := os.MkdirAll(filepath.Join(projects, "-w"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "-w", "c.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if gone() {
		t.Error("another folder has the transcript, and it's gone")
	}
}

// A pane whose tag names no row, and that tmux won't retag, is that pane's
// problem: the other panes, and their agents, are still live.
func TestOneUnresolvablePaneLeavesTheOthersLive(t *testing.T) {
	st, restoring, w := twoConversations(t)
	fakeTmuxPanes(t, []tmux.Pane{
		{ID: "%5", WsSession: fakeTask(2), WsPane: fakePane(2)},
		{ID: "%6", WsSession: fakeTask(2), WsPane: "zzzzzzzz"},
	}, nil)
	old := setPaneOption
	setPaneOption = func(tmuxPane, key, value string) error {
		if tmuxPane == "%6" {
			return errors.New("tmux set-option: refused")
		}
		return old(tmuxPane, key, value)
	}
	t.Cleanup(func() { setPaneOption = old })

	if inRecords, inMigrate := runningAgentIsLive(t, st, restoring, w); !inRecords || !inMigrate {
		t.Errorf("the running agent is live to Records: %v, to LiveTest: %v; want both", inRecords, inMigrate)
	}
	panes, err := statusreport.LivePanes(st.DB, listPanes, setPaneTag, logf)
	if err != nil || len(panes) != 2 || panes[1].WsPane != "" {
		t.Errorf("livePanes = %+v, %v; want both panes, %%6 with no wisp id", panes, err)
	}
}

// tmux failing to list its panes while it runs says nothing about which
// agents are gone: each one recorded at a %N counts as live, so its
// conversation isn't resumed elsewhere and its worktree isn't moved under
// it. With no tmux server at all, none is live, and that isn't logged.
func TestListingPanesFailsKeepsRunningAgentsConversations(t *testing.T) {
	st, restoring, w := twoConversations(t)
	fakeTmuxPanes(t, nil, errors.New("tmux list-panes: exit status 1"))
	if inRecords, inMigrate := runningAgentIsLive(t, st, restoring, w); !inRecords || !inMigrate {
		t.Errorf("after a failed listing, the running agent is live to Records: %v, to LiveTest: %v; want both", inRecords, inMigrate)
	}

	st, restoring, w = twoConversations(t)
	fakeTmuxPanes(t, nil, fmt.Errorf("tmux list-panes: %w", tmux.ErrNoServer))
	if inRecords, inMigrate := runningAgentIsLive(t, st, restoring, w); inRecords || inMigrate {
		t.Errorf("with no tmux server, the running agent is live to Records: %v, to LiveTest: %v; want neither", inRecords, inMigrate)
	}
	if len(logged) != 0 {
		t.Errorf("no tmux server was logged:\n%s", strings.Join(logged, "\n"))
	}
}

// With no tmux binary there's no tmux server either: no agent is live,
// and that isn't logged.
func TestNoTmuxBinaryMeansNoAgentIsLive(t *testing.T) {
	st, restoring, w := twoConversations(t)
	t.Setenv("PATH", t.TempDir()) // tmux's own error for a missing binary
	_, noBinary := tmux.ListPanes()
	if noBinary == nil || !tmux.Unavailable(noBinary) {
		t.Fatalf("tmux.ListPanes with no tmux binary = %v, want an error that wraps exec.ErrNotFound", noBinary)
	}
	fakeTmuxPanes(t, nil, noBinary)
	if inRecords, inMigrate := runningAgentIsLive(t, st, restoring, w); inRecords || inMigrate {
		t.Errorf("with no tmux binary, the running agent is live to Records: %v, to LiveTest: %v; want neither", inRecords, inMigrate)
	}
	if len(logged) != 0 {
		t.Errorf("no tmux binary was logged:\n%s", strings.Join(logged, "\n"))
	}
}

// A failing database's error says whose number was being read.
func TestTaskNumberSaysWhoseNumberItReads(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, err = resume.Number(st, task.ID("qid::task:00000000-0000-7000-8000-000000000001"), "feat")
	if err == nil || !strings.HasPrefix(err.Error(), "reading feat's port number: ") || errs.CodeOf(err) != errs.Internal {
		t.Errorf("taskNumber on a closed database = %v, want an internal error starting reading feat's port number: ", err)
	}
}

// A task whose setup never ran has no number: ports says 0, and its
// sessions get no WISP_NUMBER. wisp info's "none yet" for it is the CLI's
// TestNumberLineShowsThePortBlock.
func TestATaskWhoseSetupNeverRanHasNoNumber(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := addtest.Worktree(t, st, "backend", "feat-x")

	n, err := ports.Number(st.DB, w.TaskID.Qid())
	if err != nil || n != 0 {
		t.Fatalf("ports.Number = %d, %v; want 0", n, err)
	}
	if env := resume.SessionEnv(n); env != nil {
		t.Errorf("SessionEnv = %v, want no WISP_NUMBER", env)
	}
}

// The setup run resume.BeginSetup begins gives the task its number, the
// one ports keeps, and resume.SetupEnv passes it on as WISP_NUMBER.
func TestSetupStillGetsItsNumber(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := filepath.Join(t.TempDir(), "backend", "feat")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: dir}
	if err := addtest.Record(st, w, filepath.Dir(dir), actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if n, err := ports.Number(st.DB, w.TaskID.Qid()); err != nil || n != 0 {
		t.Fatalf("number %d, %v before setup, want none", n, err)
	}
	id, err := resume.BeginSetup(st, w, func(what string, err error) {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := resume.Number(st, w.TaskID, w.SessionName())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("the task's number after its first setup run = %d, want 1", n)
	}
	if env := resume.SetupEnv("", w, n); env.Number != n {
		t.Errorf("SetupEnv's number = %d, want %d", env.Number, n)
	}
	// The log lands at logs/setup-<repo>--<name>-<time>-<id>.log.
	r, err := setupruns.Latest(st, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != id {
		t.Fatalf("latest run %v, want the one just begun (%v)", r.ID, id)
	}
	if dir := filepath.Dir(r.LogPath); dir != filepath.Join(filepath.Dir(st.Path), "logs") {
		t.Errorf("log in %s, want the logs folder beside the database", dir)
	}
	logName := regexp.MustCompile(`^setup-backend--feat-\d{8}-\d{6}-[a-z2-7]{8}\.log$`)
	if base := filepath.Base(r.LogPath); !logName.MatchString(base) {
		t.Errorf("log name %q doesn't match %s", base, logName)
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

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// resumeDeps is resume's Deps over st, with tmux's panes and tags
// (listPanes, setPaneTag) and hook.log for what fails along the way.
func resumeDeps(st *sqlite.Store, cfg resume.Config) resume.Deps {
	return resume.Deps{Store: st, Config: cfg, Exe: process.Self(), Logf: logf,
		ListPanes: func() ([]tmux.Pane, error) { return listPanes() }, SetPaneTag: setPaneTag}
}

// listPanes and setPaneOption are tmux's, and tests stand in for them.
var (
	listPanes     = tmux.ListPanes
	setPaneOption = tmux.SetPaneOption
)

// setPaneTag tags a pane with its id.
func setPaneTag(tmuxPane, id string) error { return setPaneOption(tmuxPane, pane.Tag, id) }

// logged is what the domains logged since the test's store was made: the
// CLI writes it to hook.log.
var logged []string

// logf records a line in logged.
func logf(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
