package migrate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-orchestration/resume"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-workflow/activity"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	statusreport "wisp/lib/domain-status/report"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// migrateFixture is a database and config with an old root and a tasks
// folder in a temporary folder, and tmux pointed at a server that isn't
// running, so nothing looks live.
func migrateFixture(t *testing.T) (*sqlite.Store, *migrate.Config) {
	t.Helper()
	t.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-none-%d", os.Getpid()))
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(filepath.Join(root, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, &migrate.Config{Task: taskconfig.Section{TasksDir: filepath.Join(root, "tasks")},
		Worktree: worktreeconfig.Section{OldRoot: filepath.Join(root, "old")}}
}

// oldLoneRecord records a lone worktree at old/<repo>/<name>, its folder
// made.
func oldLoneRecord(t *testing.T, st *sqlite.Store, cfg *migrate.Config, repo, name string) *task.Worktree {
	t.Helper()
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo,
		Path: filepath.Join(cfg.Worktree.OldRoot, repo, name), CreatedAt: time.Now().UTC()}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

// A failure moving the resume folders leaves the worktrees, the task's
// name and folder, the session and the snapshot as they were, and records
// no move.
func TestMigrateRollsBackWhenAPartFails(t *testing.T) {
	st, id, folder := movingTask(t)
	before := recordsOf(t, st, id)
	if !strings.Contains(before, "session cache-tab 0") || !strings.Contains(before, "snapshot ") {
		t.Fatalf("the fixture has no session or snapshot:\n%s", before)
	}
	failResumeMoves(t, st)

	err := moveRecordsAs(st, &migrate.Config{Task: taskconfig.Section{TasksDir: filepath.Dir(folder)}}, id, "fix-login")

	if err == nil || !strings.Contains(err.Error(), "wisp-test-abort") {
		t.Fatalf("records = %v, want the resume folders' failure", err)
	}
	if after := recordsOf(t, st, id); after != before {
		t.Errorf("records after a failed migrate:\n%s\nwant them as they were:\n%s", after, before)
	}
	if evs, err := eventlog.Find(st.DB, eventlog.Migrated, "", "", ""); err != nil || len(evs) != 0 {
		t.Errorf("migrated events = %+v (%v), want none", evs, err)
	}
}

// moveRecordsAs runs the migrate workflow's records step alone, as the
// user, in one transaction, as the engine runs it: it moves taskID's
// records into cfg's tasks folder under name. A failure rolls it back.
func moveRecordsAs(st *sqlite.Store, cfg *migrate.Config, taskID task.ID, name string) error {
	in, err := json.Marshal(migrate.Input{TaskID: taskID, Name: name})
	if err != nil {
		return err
	}
	records := migrate.Workflow(migrate.Deps{Store: st, Exe: process.Self(), Logf: logf, Capturer: testCapturer(st),
		Config: *cfg}).Activities["records"]
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ctx := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	if _, err := records.Do(ctx, activity.Call{Input: in, Tx: tx, Out: io.Discard, Stdout: io.Discard}); err != nil {
		return err
	}
	return tx.Commit()
}

// Migrate moves the snapshot's pane folders and the agents' resume
// folders with the task.
func TestMigrateRecordsMovesSnapshotAndResumeDirs(t *testing.T) {
	st, id, folder := movingTask(t)
	to := filepath.Join(filepath.Dir(folder), "fix-login")

	if err := moveRecordsAs(st, &migrate.Config{Task: taskconfig.Section{TasksDir: filepath.Dir(folder)}}, id, "fix-login"); err != nil {
		t.Fatal(err)
	}

	var cwd string
	snap, err := snapshot.Get(st, id.Qid())
	if err != nil || snap == nil {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	want := filepath.Join(to, "backend")
	if got := snap.Windows[0].Panes[0].Dir; got != want {
		t.Errorf("snapshot pane folder = %q, want %q", got, want)
	}
	if err := st.DB.QueryRow("SELECT resume_cwd FROM agent WHERE pane_id = ?", fakePane(1)).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	if cwd != want {
		t.Errorf("resume folder = %q, want %q", cwd, want)
	}
}

// A stopped lone worktree migrated keeps its session stopped under the
// task's name, its snapshot's windows named by repo and its pane folders
// moved, so wisp resume rebuilds it.
func TestMigrateMovesAStoppedTasksSnapshotUnderItsNewName(t *testing.T) {
	st, cfg := migrateFixture(t)
	w := oldLoneRecord(t, st, cfg, "backend", "feat")
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Windows: []snapshot.Window{
		{Name: "claude", Panes: []snapshot.Pane{{ID: pane.ID(fakePane(1)), Dir: w.Path}}},
		{Name: "terminal", Panes: []snapshot.Pane{{ID: pane.ID(fakePane(2)), Dir: filepath.Join(w.Path, "sub")}}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := session.SetStopped(st.DB, w.TaskID.Qid(), true); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(cfg.Task.TasksDir, "feat")
	cfg.Session.Windows = []sessionconfig.Window{{Name: "claude", Command: "claude"}, {Name: "terminal"}}
	cfg.Agent.Restore.Allow = []string{"claude"}

	if err := moveRecordsAs(st, cfg, w.TaskID, "feat"); err != nil {
		t.Fatal(err)
	}

	if tk, err := task.GetTask(st, w.TaskID); err != nil || tk.Name != "feat" || tk.Folder != folder {
		t.Errorf("task = %+v (%v), want feat in %s", tk, err, folder)
	}
	if s, err := session.Get(st, w.TaskID.Qid()); err != nil || s.Name != "feat" || !s.Stopped {
		t.Errorf("session = %+v (%v), want feat, stopped", s, err)
	}
	snap, err := snapshot.Get(st, w.TaskID.Qid())
	if err != nil || snap == nil {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	ws := snap.Windows
	if ws[0].Name != "claude" || ws[0].Panes[0].Dir != folder ||
		ws[1].Name != "backend:terminal" || ws[1].Panes[0].Dir != filepath.Join(folder, "backend", "sub") {
		t.Errorf("snapshot windows after the move = %+v", ws)
	}
}

// movingTask is a store holding task cache-tab, in folder, with backend's
// worktree, a snapshot whose pane is in that worktree, and pane p1, whose
// agent's resume folder is the worktree too.
func movingTask(t *testing.T) (st *sqlite.Store, taskID task.ID, folder string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder = filepath.Join(t.TempDir(), "cache-tab")
	w := &task.Worktree{Name: "cache-tab", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: time.Now().UTC()}
	if err := addtest.Record(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Windows: []snapshot.Window{{Name: "backend:terminal",
		Panes: []snapshot.Pane{{ID: pane.ID(fakePane(1)), Dir: w.Path}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, ?)`, fakePane(1), displayOf(fakePane(1)), w.TaskID, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', ?, ?)`, fakeAgent(1), displayOf(fakeAgent(1)), w.TaskID, fakePane(1), w.Path, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	return st, w.TaskID, folder
}

// failResumeMoves makes every update of an agent fail, so moving the
// resume folders fails after the worktrees and the snapshot have moved.
func failResumeMoves(t *testing.T, st *sqlite.Store) {
	t.Helper()
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_agent_update BEFORE UPDATE ON agent BEGIN SELECT RAISE(ABORT, 'wisp-test-abort'); END`); err != nil {
		t.Fatal(err)
	}
}

// recordsOf is what rename and migrate change of a task: its worktrees'
// names and paths, its name and folder, its session's tmux name and
// stopped, its snapshot, and its agents' resume folders.
func recordsOf(t *testing.T, st *sqlite.Store, taskID task.ID) string {
	t.Helper()
	var b strings.Builder
	var name, folder string
	if err := st.DB.QueryRow("SELECT name, folder FROM task WHERE id = ?", taskID).Scan(&name, &folder); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&b, "task %s %s\n", name, folder)
	for _, q := range []string{
		"SELECT 'session ' || tmux_name || ' ' || stopped FROM session WHERE id = ?",
		"SELECT 'snapshot ' || layout || ' ' || taken_at FROM snapshot WHERE session_id = ?",
		"SELECT w.name || ' ' || w.path FROM worktree w JOIN task_member m ON m.worktree_id = w.id WHERE m.task_id = ? ORDER BY w.id",
		"SELECT id || ' ' || resume_cwd FROM agent WHERE task_id = ? ORDER BY id",
	} {
		rows, err := st.DB.Query(q, taskID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, s)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func fakePane(n uint64) string { return string(qidtest.ID[qid.Pane](n)) }

func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// logf is the workflow's log of what fails along the way, which these
// tests don't read.
func logf(string, ...any) {}

// resumeDeps is resume's Deps over st, with tmux's panes and tags
// (listPanes, setPaneTag) and hook.log for what fails along the way.
func resumeDeps(st *sqlite.Store, cfg resume.Config) resume.Deps {
	return resume.Deps{Store: st, Config: cfg, Exe: process.Self(), Logf: logf,
		ListPanes: func() ([]tmux.Pane, error) { return listPanes() }, SetPaneTag: setPaneTag}
}

// resolveTags gives p's tags as qids (report.ResolveTags): a tag set
// before migration 16 holds a display id, and a pane tag that names no row
// is replaced in tmux by a new pane qid.
func resolveTags(st *sqlite.Store, p tmux.Pane) (tmux.Pane, error) {
	return statusreport.ResolveTags(st.DB, p, setPaneTag, logf)
}

// testCapturer is snapshot's Capturer over st, reading and registering
// panes through tmux (resolveTags, resumeDeps).
func testCapturer(st *sqlite.Store) snapshot.Capturer {
	return snapshot.Capturer{
		Resolve: func(p tmux.Pane) (tmux.Pane, error) { return resolveTags(st, p) },
		Register: func(tmuxPane string) (string, error) {
			p, err := resumeDeps(st, resume.Config{}).RegisterPane(tmuxPane)
			return p.WsPane, err
		},
		Logf: logf,
	}
}

// listPanes is tmux's pane list, with each pane's tags as tmux has them.
var listPanes = tmux.ListPanes

// setPaneTag tags a pane with its id.
func setPaneTag(tmuxPane, id string) error { return tmux.SetPaneOption(tmuxPane, pane.Tag, id) }
