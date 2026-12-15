package command

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	domainconv "wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// before16 is a sandbox whose wisp.db was at migration 15 when wisp
// recorded task feat (display id k7wq2m3x) with its worktree backend, its
// session, its pane 77777777 and an agent in that pane. The next wisp to
// open it runs migration 16, as an upgrade does.
type before16 struct {
	*sandbox
	db       string
	tmuxPane string // the pane tagged 77777777, "" when tmux has no session feat
	taskQid  string // T, the task's qid after 16
	paneQid  string // P, the pane's qid after 16
	agentQid string // the agent's qid after 16
}

// newBefore16 builds it. When running, tmux has session feat tagged
// @ws_session=k7wq2m3x, with its pane tagged @ws_pane=77777777, as wisp
// tagged them before the upgrade; otherwise the pane was last at %90. The
// statements at15 gives run after those rows are in, before 16.
func newBefore16(t *testing.T, config string, running bool, at15 func(*before16) []string) *before16 {
	t.Helper()
	s := newSandbox(t, config)
	s.NoClaude()
	b := &before16{sandbox: s, db: s.Path("state/wisp/wisp.db")}
	folder := s.Path("worktrees/feat")
	path := filepath.Join(folder, "backend")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	tmuxPane, window := "%90", "@90"
	if running {
		s.Tmux("new-session", "-d", "-s", "feat", "-n", "backend:terminal", "-c", path)
		b.tmuxPane = s.Tmux("display-message", "-p", "-t", "=feat:", "#{pane_id}")
		tmuxPane, window = b.tmuxPane, s.Tmux("display-message", "-p", "-t", "=feat:", "#{window_id}")
		s.Tmux("set-option", "-t", "=feat:", "@ws_session", "k7wq2m3x")
		s.Tmux("set-option", "-p", "-t", b.tmuxPane, "@ws_pane", "77777777")
	}

	fixture, err := filepath.Abs("testdata/wisp-at-15.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(b.db), 0o700); err != nil {
		t.Fatal(err)
	}
	s.Run(s.Home, "sqlite3", b.db, ".read "+fixture)
	rows := []string{
		`INSERT INTO task (id, name, folder, created_at) VALUES ('k7wq2m3x', 'feat', '` + folder + `', '2026-11-01T09:00:00.000000000Z')`,
		`INSERT INTO worktree (id, repo, repo_name, name, path, created_at)
			VALUES ('w2w2w2w2', 'github.com/acme/backend', 'backend', 'feat', '` + path + `', '2026-11-01T09:00:00.000000000Z')`,
		`INSERT INTO task_member (worktree_id, task_id) VALUES ('w2w2w2w2', 'k7wq2m3x')`,
		`INSERT INTO session (id, key, tmux_name) VALUES ('k7wq2m3x', 'k7wq2m3x', 'feat')`,
		`INSERT INTO pane (id, session_id, tmux_pane, window, created_at)
			VALUES ('77777777', 'k7wq2m3x', '` + tmuxPane + `', '` + window + `', '2026-11-01T09:00:01.000000000Z')`,
		`INSERT INTO agent (id, task_id, pane_id, harness, started_at)
			VALUES ('a3a3a3a3', 'k7wq2m3x', '77777777', 'claude', '2026-11-01T09:00:02.000000000Z')`,
	}
	if at15 != nil {
		rows = append(rows, at15(b)...)
	}
	for _, q := range rows {
		s.Run(s.Home, "sqlite3", b.db, q)
	}

	st, err := sqlite.Open(b.db) // migration 16
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for table, id := range map[string]*string{"task": &b.taskQid, "pane": &b.paneQid, "agent": &b.agentQid} {
		display := map[string]string{"task": "k7wq2m3x", "pane": "77777777", "agent": "a3a3a3a3"}[table]
		if err := st.DB.QueryRow("SELECT id FROM "+table+" WHERE display_id = ?", display).Scan(id); err != nil {
			t.Fatalf("the %s whose display id is %s: %v", table, display, err)
		}
	}
	return b
}

// read reads one value from the sandbox's database.
func (b *before16) read(query string) string {
	b.T.Helper()
	return b.Run(b.Home, "sqlite3", b.db, query)
}

// tags reads the session's and the pane's tags as tmux has them.
func (b *before16) tags() (string, string) {
	b.T.Helper()
	return b.Tmux("show-options", "-qv", "-t", "=feat:", "@ws_session"),
		b.Tmux("show-options", "-pqv", "-t", b.tmuxPane, "@ws_pane")
}

// A session and pane tagged before migration 16 hold display ids: they
// resolve to their rows' qids, and tmux keeps the tags as they are.
func TestResolveTagsReadsTagsFromBefore16(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	t.Setenv("WISP_TMUX_SOCKET", b.Sock)
	st, err := sqlite.Open(b.db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := tmux.PaneInfo(b.tmuxPane)
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolveTags(st, p)
	if err != nil || got.WsSession != b.taskQid || got.WsPane != b.paneQid {
		t.Errorf("resolveTags = session %q, pane %q, %v; want %s, %s", got.WsSession, got.WsPane, err, b.taskQid, b.paneQid)
	}
	if session, pane := b.tags(); session != "k7wq2m3x" || pane != "77777777" {
		t.Errorf("tmux tags after resolving: @ws_session %q, @ws_pane %q; want them unchanged", session, pane)
	}
}

// A pane tag that names no row is a pane wisp never recorded: tmux gets a
// new pane qid for it. A session tag that names no task is no session's.
func TestResolveTagsReplacesAPaneTagThatNamesNoRow(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	t.Setenv("WISP_TMUX_SOCKET", b.Sock)
	b.Tmux("set-option", "-t", "=feat:", "@ws_session", "zzzzzzzz")
	b.Tmux("set-option", "-p", "-t", b.tmuxPane, "@ws_pane", "zzzzzzzz")
	st, err := sqlite.Open(b.db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := tmux.PaneInfo(b.tmuxPane)
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolveTags(st, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.WsSession != "" {
		t.Errorf("a session tag naming no task resolved to %q, want none", got.WsSession)
	}
	if _, err := qid.ParseOf[qid.Pane](got.WsPane); err != nil {
		t.Errorf("a pane tag naming no row resolved to %q: %v", got.WsPane, err)
	}
	if session, pane := b.tags(); session != "zzzzzzzz" || pane != got.WsPane {
		t.Errorf("tmux tags: @ws_session %q, @ws_pane %q; want zzzzzzzz and %s", session, pane, got.WsPane)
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
	if got, err := resolveTags(st, p); err != nil || got != p {
		t.Errorf("resolveTags = %+v, %v; want %+v unchanged", got, err, p)
	}
}

// Only tags.go reads @ws_session and @ws_pane: everything else gets them
// through it, as qids. tmux.PaneInfo and tmux.ListPanes read them raw, so
// they're called only there too, and so is tmux.ListAllPanes: snapshots
// are captured by domain-session's snapshot.Capturer, which resolves each
// line through what it's given. pick, taskhook and the apps don't read the
// tags at all; wispd passes the tmux reads to the domains as values.
func TestOnlyTagsGoReadsTheTags(t *testing.T) {
	raw := regexp.MustCompile(`@ws_session|@ws_pane|\btmux\.(PaneInfo|ListPanes|SessionOption|ListAllPanes)\(|\b(sessionTag|paneTag)\b`)
	var files []string
	for _, dir := range []string{".", "../pick", "../taskhook", "../apps"} {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && dir == "." && path != "." {
				return filepath.SkipDir // command's own files only
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") && path != "tags.go" {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) < 40 {
		t.Fatalf("found only %d files to check: %v", len(files), files)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			code, _, _ := strings.Cut(line, "//")
			if raw.MatchString(code) {
				t.Errorf("%s:%d reads a tag outside tags.go: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// twoConversations is a store where the agent of pane restoring, in a
// session being restored, and the running agent of pane running, at tmux's
// %5 in another session, are in one conversation, c. The running agent is
// working. It returns the store, the restoring pane and the running pane's
// worktree.
func twoConversations(t *testing.T) (st *sqlite.Store, restoring string, w *task.Worktree) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // hook.log goes there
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
	panes, err := livePanes(st)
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
	if _, err := os.Stat(hookLog()); err == nil {
		b, _ := os.ReadFile(hookLog())
		t.Errorf("no tmux server was logged:\n%s", b)
	}
}

// With no tmux binary there's no tmux server either: no agent is live,
// and that isn't logged.
func TestNoTmuxBinaryMeansNoAgentIsLive(t *testing.T) {
	st, restoring, w := twoConversations(t)
	fakeTmuxPanes(t, nil, fmt.Errorf("tmux list-panes: %w", &exec.Error{Name: "tmux", Err: exec.ErrNotFound}))
	if inRecords, inMigrate := runningAgentIsLive(t, st, restoring, w); inRecords || inMigrate {
		t.Errorf("with no tmux binary, the running agent is live to Records: %v, to LiveTest: %v; want neither", inRecords, inMigrate)
	}
	if _, err := os.Stat(hookLog()); err == nil {
		b, _ := os.ReadFile(hookLog())
		t.Errorf("no tmux binary was logged:\n%s", b)
	}
}
