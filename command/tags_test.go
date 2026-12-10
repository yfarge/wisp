package command

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"wisp/lib/common/qid"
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
	s.noClaude()
	b := &before16{sandbox: s, db: s.path("state/wisp/wisp.db")}
	folder := s.path("worktrees/feat")
	path := filepath.Join(folder, "backend")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	tmuxPane, window := "%90", "@90"
	if running {
		s.tmux("new-session", "-d", "-s", "feat", "-n", "backend:terminal", "-c", path)
		b.tmuxPane = s.tmux("display-message", "-p", "-t", "=feat:", "#{pane_id}")
		tmuxPane, window = b.tmuxPane, s.tmux("display-message", "-p", "-t", "=feat:", "#{window_id}")
		s.tmux("set-option", "-t", "=feat:", "@ws_session", "k7wq2m3x")
		s.tmux("set-option", "-p", "-t", b.tmuxPane, "@ws_pane", "77777777")
	}

	fixture, err := filepath.Abs("testdata/wisp-at-15.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(b.db), 0o700); err != nil {
		t.Fatal(err)
	}
	s.run(s.home, "sqlite3", b.db, ".read "+fixture)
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
		s.run(s.home, "sqlite3", b.db, q)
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
	b.t.Helper()
	return b.run(b.home, "sqlite3", b.db, query)
}

// tags reads the session's and the pane's tags as tmux has them.
func (b *before16) tags() (string, string) {
	b.t.Helper()
	return b.tmux("show-options", "-qv", "-t", "=feat:", "@ws_session"),
		b.tmux("show-options", "-pqv", "-t", b.tmuxPane, "@ws_pane")
}

// A session and pane tagged before migration 16 hold display ids: they
// resolve to their rows' qids, and tmux keeps the tags as they are.
func TestResolveTagsReadsTagsFromBefore16(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	t.Setenv("WISP_TMUX_SOCKET", b.sock)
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
	t.Setenv("WISP_TMUX_SOCKET", b.sock)
	b.tmux("set-option", "-t", "=feat:", "@ws_session", "zzzzzzzz")
	b.tmux("set-option", "-p", "-t", b.tmuxPane, "@ws_pane", "zzzzzzzz")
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

// Only tags.go reads @ws_session and @ws_pane: everything else in command
// gets them through it, as qids. tmux.PaneInfo and tmux.ListPanes read
// them raw, so they're called only there too. (captureSnapshots lists them
// with snapshotFormat and resolves each line.)
func TestOnlyTagsGoReadsTheTags(t *testing.T) {
	raw := regexp.MustCompile(`@ws_session|@ws_pane|\btmux\.(PaneInfo|ListPanes|SessionOption)\(|\b(sessionTag|paneTag)\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == "tags.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if code, _, _ := strings.Cut(line, "//"); raw.MatchString(code) {
				t.Errorf("%s:%d reads a tag outside tags.go: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
