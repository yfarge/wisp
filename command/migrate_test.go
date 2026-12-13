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
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/migrate"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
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
	if err := saveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestMigratePlanSkipsTasksWithAgentsWorkingOrWaiting(t *testing.T) {
	st, cfg := migrateFixture(t)
	working := oldLoneRecord(t, st, cfg, "backend", "busy")
	waiting := oldLoneRecord(t, st, cfg, "backend", "asking")
	quiet := oldLoneRecord(t, st, cfg, "backend", "quiet")
	statuses := map[task.ID][]string{
		working.TaskID: {"idle", "working"},
		waiting.TaskID: {"needs_you"},
		quiet.TaskID:   {"done", "idle"},
	}

	steps, err := migratePlan(st, cfg, func(w *task.Worktree) []string { return statuses[w.TaskID] })
	if err != nil {
		t.Fatal(err)
	}
	byTask := map[string]migrateStep{}
	for _, s := range steps {
		byTask[s.Task] = s
	}
	if len(byTask) != 3 {
		t.Fatalf("steps = %+v, want one for each of busy, asking and quiet", steps)
	}
	if skip := byTask["busy"].Skip; !strings.Contains(skip, "working") {
		t.Errorf("busy's skip = %q, want it skipped for its working agent", skip)
	}
	if skip := byTask["asking"].Skip; !strings.Contains(skip, "waiting on you") {
		t.Errorf("asking's skip = %q, want it skipped for its agent waiting on you", skip)
	}
	q := byTask["quiet"]
	if q.Skip != "" {
		t.Errorf("quiet is skipped: %s", q.Skip)
	}
	if want := filepath.Join(cfg.TasksDir, "quiet", "backend"); q.From != quiet.Path || q.To != want {
		t.Errorf("quiet moves %s → %s, want %s → %s", q.From, q.To, quiet.Path, want)
	}
}

func TestMigratePlanSkipsTwoLoneWorktreesWithOneName(t *testing.T) {
	st, cfg := migrateFixture(t)
	oldLoneRecord(t, st, cfg, "backend", "feat")
	oldLoneRecord(t, st, cfg, "frontend", "feat")
	oldLoneRecord(t, st, cfg, "frontend", "other")

	steps, err := migratePlan(st, cfg, func(*task.Worktree) []string { return nil })
	if err != nil {
		t.Fatal(err)
	}
	want := "two worktrees called feat (in backend, frontend) would become one task: rename one first; rerun with --name backend/feat=feat-backend"
	n := 0
	for _, s := range steps {
		switch s.Task {
		case "feat":
			n++
			if s.Skip != want {
				t.Errorf("%s's skip = %q, want %q", s.From, s.Skip, want)
			}
		case "other":
			if s.Skip != "" {
				t.Errorf("other is skipped: %s", s.Skip)
			}
		}
	}
	if n != 2 {
		t.Errorf("steps = %+v, want both feats", steps)
	}
}

// What's already at the destination is never overwritten or merged into.
func TestMigratePlanSkipsADestinationThatsTaken(t *testing.T) {
	st, cfg := migrateFixture(t)
	w := oldLoneRecord(t, st, cfg, "backend", "feat")
	taken := filepath.Join(cfg.TasksDir, "feat", "backend")
	if err := os.MkdirAll(taken, 0o755); err != nil {
		t.Fatal(err)
	}

	steps, err := migratePlan(st, cfg, func(*task.Worktree) []string { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || !strings.Contains(steps[0].Skip, taken+" already exists") {
		t.Fatalf("steps = %+v, want %s skipped because %s exists", steps, w.Path, taken)
	}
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
	records := migrate.Workflow(migrateConfig(st, cfg), migrate.Steps{}).Activities["records"]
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

func TestMigrateLockHeldIsAConflict(t *testing.T) {
	isolatedState(t)
	held, err := migrateLock(false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	_, err = migrateLock(false)

	codeErr(t, err, errs.Conflict, "a wisp migrate is already running (it may be moving the task you ran it from); run it again once it's done")
}

// A step that fails is said on its own line, and once every step has run,
// migrate says to run it again and exits 1, with nothing more.
func TestMigrateWithAFailedStepFailsQuietly(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat")) // git can't follow the move: the step fails

	stdout, stderr, code := s.wispSplit("migrate --yes", s.home, nil, "", "migrate", "--yes")

	if code != 1 {
		t.Errorf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 ||
		!strings.HasPrefix(lines[0], "wisp: backend/feat: ") || !strings.Contains(lines[0], "can't find the backend repo") ||
		lines[1] != "wisp: run wisp migrate again to finish what failed" {
		t.Errorf("stderr:\n%s\nwant the step's failure, then only: wisp: run wisp migrate again to finish what failed", stderr)
	}
	if !exists(old) || !s.hasRecord(old) {
		t.Error("the worktree or its record moved")
	}
}

// A migrate run whose undo doesn't finish is given back, by its task,
// for wisp migrate to skip. Its child already said why, so a quiet
// error, wrapped or not, adds no line of its own.
func TestFinishMigrateUndosGivesBackOneThatDoesntFinish(t *testing.T) {
	st, cfg := storeAndConfig(t)
	w := addTaskIn(t, st, cfg, "ENG-1")
	held := undoingRun(t, st, cfg, run.Begin{Workflow: migrate.Name, Plan: migrate.Plan(), LockKey: string(w.TaskID),
		TaskID: w.TaskID.Qid(), Task: "ENG-1", Input: migrate.Input{TaskID: w.TaskID, Name: "ENG-1"}})
	saved := resumeInChild
	resumeInChild = func(run.Run) error { return fmt.Errorf("the child: %w", errs.Quiet(errs.Internal)) }
	t.Cleanup(func() { resumeInChild = saved })

	var stuck map[task.ID]run.Run
	var err error
	said := stderrOf(t, func() { stuck, err = finishMigrateUndos(st) })
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := stuck[w.TaskID]; !ok || h.ID != held.ID {
		t.Errorf("stuck = %v; want ENG-1's run %s", stuck, held.DisplayID)
	}
	if want := "wisp: finishing the undo of the migrate of ENG-1 first (run " + held.DisplayID + ")\n"; said != want {
		t.Errorf("stderr %q, want %q", said, want)
	}
}
