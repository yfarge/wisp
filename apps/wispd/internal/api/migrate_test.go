package api_test

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// lone records a git worktree of a clone at <dir>/old/backend/feat, as
// the old layout made one: a lone worktree, its own task, backend/feat.
func lone(t *testing.T, dir string) func(st *sqlite.Store) {
	return func(st *sqlite.Store) {
		_, clone, _ := gittest.RemoteRepos(t)
		path := filepath.Join(dir, "old", "backend", "feat")
		gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", path, "main")
		w := tasktest.MustAddOldLayout(t, st, &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend",
			Path: path, CreatedAt: time.Now().UTC()})
		if _, err := session.Create(st.DB, w.TaskID.Qid(), "backend/feat"); err != nil {
			t.Fatal(err)
		}
	}
}

// planOf is GET PathMigrate with names, as the client's environment env.
func (d daemon) planOf(t *testing.T, env map[string]string, names ...string) (wire.MigratePlan, error) {
	t.Helper()
	path := wire.PathMigrate
	if len(names) > 0 {
		path += "?" + url.Values{"name": names}.Encode()
	}
	var got wire.MigratePlan
	c := d.client(d.home, "", "")
	if env != nil {
		c = d.clientWithEnv(env)
	}
	err := c.Do(t.Context(), 5*time.Second, "GET", path, nil, &got)
	return got, err
}

// wisp migrate's plan is wispd's: each task of the old layout, where it
// moves, under the name --name gives it, and the tasks folder.
func TestTheMigratePlanIsWispds(t *testing.T) {
	d := fixture(t)
	got, err := d.planOf(t, nil, "backend/old=old-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.TasksDir != d.tasksDir || got.TrashDir != filepath.Join(d.tasksDir, ".trash") {
		t.Fatalf("plan = %+v, want old alone, into %s", got, d.tasksDir)
	}
	s := got.Steps[0]
	if s.Task != "old-b" || s.OldName != "backend/old" || s.To != filepath.Join(d.tasksDir, "old-b", "backend") || !s.Renamed || s.Skip != "" {
		t.Errorf("step = %+v, want backend/old moving as old-b", s)
	}
	if _, err := d.planOf(t, map[string]string{"AI_AGENT": "claude-code"}); !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's plan = %v, want refused", err)
	}
}

func isCode(err error, c errs.Code) bool {
	var we *wire.Error
	return errors.As(err, &we) && we.Code == string(c)
}

// fixtureLone is fixture with a lone worktree of the old layout,
// backend/feat, a git worktree in a folder of its own.
func fixtureLone(t *testing.T) daemon {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fixture(t, lone(t, dir))
}

// clientWithEnv is a client from home, with env as its environment.
func (d daemon) clientWithEnv(env map[string]string) *client.Client {
	return client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(d.home),
		client.WithEnv(func(k string) string { return env[k] }))
}

// A task's migrate runs in wispd: the caller watches it to its end, and
// the task is in the tasks folder. Once moved it has nothing to migrate;
// an agent is refused.
func TestAMigrateOfATaskRunsInWispd(t *testing.T) {
	d := fixtureLone(t)
	plan, err := d.planOf(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	var feat wire.MigrateStep
	for _, s := range plan.Steps {
		if s.OldName == "backend/feat" {
			feat = s
		}
	}
	if feat.TaskID == "" || feat.Skip != "" {
		t.Fatalf("plan = %+v, want backend/feat to move", plan)
	}
	got, err := d.postAs(wire.PathMigrateRun, d.home, nil, wire.MigrateTask{RunCommand: d.callerEnv(), Task: feat.TaskID})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == "" || got.Queued || got.InOwnSession {
		t.Errorf("Started = %+v, want a run to watch", got)
	}
	if state, end := lastOf(watched(t, d, got.ID)); state != string(run.Completed) || end == nil || end.Error != nil {
		t.Fatalf("the migrate ended %s, %+v; want completed", state, end)
	}
	if _, err := os.Stat(filepath.Join(d.tasksDir, "feat", "backend")); err != nil {
		t.Errorf("feat isn't in the tasks folder: %v", err)
	}
	if _, err := d.postAs(wire.PathMigrateRun, d.home, nil, wire.MigrateTask{RunCommand: d.callerEnv(), Task: feat.TaskID}); !isCode(err, errs.NotFound) {
		t.Errorf("a migrate of a task moved already = %v, want not found", err)
	}
	if _, err := d.postAs(wire.PathMigrateRun, d.home, map[string]string{"AI_AGENT": "claude-code"},
		wire.MigrateTask{RunCommand: d.callerEnv(), Task: feat.TaskID}); !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's migrate = %v, want refused", err)
	}
}

// With no undo under way and no old root, the undo and the trash do
// nothing, and say nothing; an agent is refused both.
func TestTheMigrateUndoAndTrashWithNothingToDo(t *testing.T) {
	d := fixture(t)
	for _, path := range []string{wire.PathMigrateUndo, wire.PathMigrateTrash} {
		var got wire.MigrateDone
		c := d.client(d.home, "", "")
		if err := post(c, path, d.callerEnv(), &got); err != nil || len(got.Lines) != 0 || len(got.Stuck) != 0 || got.Moved != 0 {
			t.Errorf("%s = %+v, %v; want nothing done", path, got, err)
		}
		if err := post(d.clientWithEnv(map[string]string{"AI_AGENT": "claude-code"}), path, d.callerEnv(), &got); !isCode(err, errs.RefusedForAgent) {
			t.Errorf("an agent's %s = %v, want refused", path, err)
		}
	}
}
