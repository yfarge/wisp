package command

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

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/migrate"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// migrateFixture is a database and config with an old root and a tasks
// folder in a temporary folder, and tmux pointed at a server that isn't
// running, so nothing looks live.
func migrateFixture(t *testing.T) (*sqlite.Store, *config.Config) {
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
	return st, &config.Config{TasksDir: filepath.Join(root, "tasks"), OldRoot: filepath.Join(root, "old")}
}

// oldLoneRecord records a lone worktree at old/<repo>/<name>, its folder
// made.
func oldLoneRecord(t *testing.T, st *sqlite.Store, cfg *config.Config, repo, name string) *task.Worktree {
	t.Helper()
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo,
		Path: filepath.Join(cfg.OldRoot, repo, name), CreatedAt: time.Now().UTC()}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestAMovePutsAgentsAtTheTaskFolderAndNamesWindowsByRepo(t *testing.T) {
	m := task.Move{Name: "feat", From: "/old/backend/feat", To: "/t/feat/backend", Folder: "/t/feat", Repo: "backend",
		AgentWindow: func(name string) bool { return name == "claude" }}
	for _, c := range []struct {
		path  string
		agent bool
		want  string
	}{
		{"/old/backend/feat", true, "/t/feat"},
		{"/old/backend/feat", false, "/t/feat/backend"},
		{"/old/backend/feat/lib", true, "/t/feat/backend/lib"},
		{"/elsewhere", true, "/elsewhere"},
	} {
		if got := m.Path(c.path, c.agent); got != c.want {
			t.Errorf("Path(%s, agent %v) = %s, want %s", c.path, c.agent, got, c.want)
		}
	}
	for name, want := range map[string]string{"claude": "claude", "terminal": "backend:terminal", "backend:server": "backend:server"} {
		if got := m.Window(name); got != want {
			t.Errorf("Window(%s) = %s, want %s", name, got, want)
		}
	}
	task := task.Move{Name: "T", From: "/old/T", To: "/t/T", Folder: "/t/T"}
	if got := task.Window("backend:terminal"); got != "backend:terminal" {
		t.Errorf("a task's window %s is renamed %s", "backend:terminal", got)
	}
	if got := task.Path("/old/T", true); got != "/t/T" {
		t.Errorf("a task's agent at its folder goes to %s, want /t/T", got)
	}
}

// A failure moving the resume folders leaves the worktrees, the task's
// name and folder, the session and the snapshot as they were, and records
// no move.
func TestMigrateRollsBackWhenAPartFails(t *testing.T) {
	st, id, folder := movingTask(t)
	before := recordsOf(t, st, id)
	if !strings.Contains(before, "session ENG-1 0") || !strings.Contains(before, "snapshot ") {
		t.Fatalf("the fixture has no session or snapshot:\n%s", before)
	}
	failResumeMoves(t, st)

	err := moveRecordsAs(st, &config.Config{TasksDir: filepath.Dir(folder)}, id, "ENG-2")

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
func moveRecordsAs(st *sqlite.Store, cfg *config.Config, taskID task.ID, name string) error {
	in, err := json.Marshal(migrate.Input{TaskID: taskID, Name: name})
	if err != nil {
		return err
	}
	c := cfg.Sections()
	records := migrate.Workflow(migrate.Deps{Store: st, Exe: process.Self(), Logf: hookLogf, Capturer: testCapturer(st),
		Config: migrate.Config{Task: c.Task, Worktree: c.Worktree, Repo: c.Repo, Session: c.Session, Agent: c.Agent}}).Activities["records"]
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
	to := filepath.Join(filepath.Dir(folder), "ENG-2")

	if err := moveRecordsAs(st, &config.Config{TasksDir: filepath.Dir(folder)}, id, "ENG-2"); err != nil {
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
	folder := filepath.Join(cfg.TasksDir, "feat")
	cfg.Windows = []config.Window{{Name: "claude", Command: "claude"}, {Name: "terminal"}}
	cfg.Restore.Allow = []string{"claude"}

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

// A step that fails is said on its own line, and once every step has run,
// migrate says to run it again and exits 1, with nothing more.
func TestMigrateWithAFailedStepFailsQuietly(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	os.RemoveAll(s.Path("src/backend/.git/worktrees/feat")) // git can't follow the move: the step fails

	stdout, stderr, code := s.WispSplit("migrate --yes", s.Home, nil, "", "migrate", "--yes")

	if code != 1 {
		t.Errorf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 ||
		!strings.HasPrefix(lines[0], "wisp: backend/feat: ") || !strings.Contains(lines[0], "can't find the backend repo") ||
		lines[1] != "wisp: run wisp migrate again to finish what failed" {
		t.Errorf("stderr:\n%s\nwant the step's failure, then only: wisp: run wisp migrate again to finish what failed", stderr)
	}
	if !testkit.Exists(old) || !s.HasRecord(old) {
		t.Error("the worktree or its record moved")
	}
}
