package runs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
)

var asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})

// agentOf is the context of an agent of t's task, with that task alone in
// its scope.
func agentOf(t *Target) context.Context {
	return actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(t.TaskID),
		Scope: actor.Scope{Tasks: []string{string(t.TaskID)}, Worktrees: []string{string(t.ID)}}})
}

func (f *fixture) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// beginIn is BeginIn as ctx's caller, in a transaction of its own.
func (f *fixture) beginIn(t *testing.T, ctx context.Context, tg *Target) (int64, bool, error) {
	t.Helper()
	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	id, took, err := BeginIn(ctx, tx, tg)
	if err != nil {
		return id, took, err
	}
	return id, took, tx.Commit()
}

func TestEveryServiceRefusesWithoutACaller(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	id, _, err := f.beginIn(t, asUser, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	files, err := LogFiles(f.st, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range files {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		call func(context.Context) error
	}{
		{"BeginIn", func(ctx context.Context) error { _, _, err := BeginIn(ctx, f.st.DB, f.ws); return err }},
		{"DeleteRun", func(ctx context.Context) error { return DeleteRun(ctx, f.st.DB, f.ws, id, true) }},
		{"Teardown", func(ctx context.Context) error { return Teardown(ctx, teardownOf(f.ws, "touch torn-down")) }},
		{"DeleteRunsFor", func(ctx context.Context) error { return DeleteRunsFor(ctx, f.st.DB, teardownOf(f.ws)) }},
		{"RemoveLogFiles", func(ctx context.Context) error { return RemoveLogFiles(ctx, teardownOf(f.ws), files) }},
	} {
		if err := c.call(context.Background()); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", c.name, err)
		}
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 1 {
		t.Errorf("%d setup runs, want the one begun", n)
	}
	if n := f.count(t, "SELECT count(*) FROM port_block"); n != 1 {
		t.Errorf("%d port blocks, want the one taken", n)
	}
	if _, err := os.Stat(filepath.Join(f.ws.Path, "torn-down")); !os.IsNotExist(err) {
		t.Errorf("Teardown with no caller ran its command: %v", err)
	}
	for _, p := range files {
		if !exists(p) {
			t.Errorf("RemoveLogFiles with no caller deleted %s", p)
		}
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// LogFiles names each of a worktree's setup logs and its setup lock file,
// read while its runs are recorded; RemoveLogFiles deletes them, and a
// file gone already is done.
func TestRemoveLogFilesDeletesTheWorktreesLogs(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	if _, _, err := f.beginIn(t, asUser, f.ws); err != nil {
		t.Fatal(err)
	}
	files, err := LogFiles(f.st, f.ws.ID)
	if err != nil || len(files) != 2 {
		t.Fatalf("log files %q, %v; want the run's log and the lock file", files, err)
	}
	for _, p := range files {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := RemoveLogFiles(asUser, teardownOf(f.ws), files); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		if exists(f) {
			t.Errorf("%s is still there", f)
		}
	}
}

// Each service checks its key as the caller in the context: an agent
// sets up only in its scope, and deletes a run only of a worktree its
// task added.
func TestTheServicesCheckTheirKeys(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	other := addWorktree(t, f.st, "other", t.TempDir())
	other.Logs = f.ws.Logs
	const setup = "agents can't rerun that task's setup: it's outside their task and its sub tasks; ask the user"
	if _, _, err := f.beginIn(t, agentOf(f.ws), other); err == nil || err.Error() != setup {
		t.Errorf("BeginIn outside the agent's scope = %v, want %q", err, setup)
	}
	id, _, err := f.beginIn(t, agentOf(f.ws), f.ws)
	if err != nil {
		t.Fatalf("BeginIn in the agent's own task = %v", err)
	}
	// You added the worktree, so its task's agent may not remove its run.
	const remove = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	if err := DeleteRun(agentOf(f.ws), f.st.DB, f.ws, id, false); err == nil || err.Error() != remove {
		t.Errorf("DeleteRun of a worktree you added = %v, want %q", err, remove)
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 1 {
		t.Errorf("%d setup runs, want the one begun", n)
	}
	// One its agent added, it may.
	if _, err := f.st.DB.Exec(`UPDATE worktree SET added_by = json_object('kind', 'agent', 'task_id', ?) WHERE id = ?`,
		string(f.ws.TaskID), string(f.ws.ID)); err != nil {
		t.Fatal(err)
	}
	if err := DeleteRun(agentOf(f.ws), f.st.DB, f.ws, id, false); err != nil {
		t.Errorf("DeleteRun of a worktree its task added = %v", err)
	}
}

// The first setup takes the task's block, and its run is the one to give
// it back.
func TestBeginInSaysWhetherItTookTheBlock(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	first, took, err := f.beginIn(t, asUser, f.ws)
	if err != nil || !took || f.ws.Number != 1 {
		t.Fatalf("the first BeginIn = %v, took %v, number %d; want the block taken, number 1", err, took, f.ws.Number)
	}
	second, took, err := f.beginIn(t, asUser, f.ws)
	if err != nil || took || f.ws.Number != 1 {
		t.Fatalf("the second BeginIn = %v, took %v, number %d; want the block kept, number 1", err, took, f.ws.Number)
	}
	r, err := Get(f.st, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.LogPath, []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := DeleteRun(asUser, f.st.DB, f.ws, second, false); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, "SELECT count(*) FROM port_block"); n != 1 {
		t.Errorf("after deleting the second run: %d port blocks, want the task's kept", n)
	}
	for range 2 { // a run already deleted is done
		if err := DeleteRun(asUser, f.st.DB, f.ws, first, true); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 0 {
		t.Errorf("%d setup runs, want none", n)
	}
	if n, err := ports.Number(f.st.DB, f.ws.TaskID); err != nil || n != 0 {
		t.Errorf("the task's number = %d, %v; want its block given back", n, err)
	}
	if _, err := os.Stat(r.LogPath); !os.IsNotExist(err) {
		t.Errorf("the first run's log: %v, want it deleted", err)
	}
}

func TestDeleteRunRefusesAnotherWorktreesRun(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	id, _, err := f.beginIn(t, asUser, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	other := addWorktree(t, f.st, "other", t.TempDir())
	if err := DeleteRun(asUser, f.st.DB, other, id, false); err == nil {
		t.Error("DeleteRun of another worktree's run = nil, want an error")
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 1 {
		t.Errorf("%d setup runs, want it kept", n)
	}
}

// teardownOf is the teardown of t's worktree, in its folder, running cmds.
func teardownOf(t *Target, cmds ...string) TeardownTarget {
	return TeardownTarget{
		Worktree: worktree.Worktree{ID: t.ID, RepoName: "backend", Name: "feat", Path: t.Path},
		TaskID:   t.TaskID,
		Dir:      t.Path,
		Commands: cmds,
		Env:      scripts.Env{Name: "feat", WorktreePath: t.Path, Number: 3},
	}
}

// An agent may tear down, and delete the runs of, only a worktree its
// task's agents added: the worktree's record says who did.
func TestTheRemoveServicesCheckTheirKey(t *testing.T) {
	f := newFixture(t)
	f.ws.Logs = LogDir(f.st)
	if _, _, err := f.beginIn(t, asUser, f.ws); err != nil {
		t.Fatal(err)
	}
	const remove = "agents can't remove that worktree: their task's agents didn't add it; ask the user"
	if err := Teardown(agentOf(f.ws), teardownOf(f.ws, "touch torn-down")); err == nil || err.Error() != remove {
		t.Errorf("Teardown of a worktree you added = %v, want %q", err, remove)
	}
	if err := DeleteRunsFor(agentOf(f.ws), f.st.DB, teardownOf(f.ws)); err == nil || err.Error() != remove {
		t.Errorf("DeleteRunsFor of a worktree you added = %v, want %q", err, remove)
	}
	if err := RemoveLogFiles(agentOf(f.ws), teardownOf(f.ws), nil); err == nil || err.Error() != remove {
		t.Errorf("RemoveLogFiles of a worktree you added = %v, want %q", err, remove)
	}
	if _, err := os.Stat(filepath.Join(f.ws.Path, "torn-down")); !os.IsNotExist(err) {
		t.Errorf("a refused Teardown ran its command: %v", err)
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 1 {
		t.Errorf("%d setup runs, want the one begun", n)
	}

	added := teardownOf(f.ws, "touch torn-down")
	added.Worktree.AddedBy = worktree.AddedBy{Kind: actor.Agent, TaskID: string(f.ws.TaskID)}
	if err := Teardown(agentOf(f.ws), added); err != nil {
		t.Errorf("Teardown of a worktree its task added = %v", err)
	}
	if err := DeleteRunsFor(agentOf(f.ws), f.st.DB, added); err != nil {
		t.Errorf("DeleteRunsFor of a worktree its task added = %v", err)
	}
	if n := f.count(t, "SELECT count(*) FROM setup_run"); n != 0 {
		t.Errorf("%d setup runs, want none", n)
	}
}

// Teardown runs each command in turn in its folder, with the worktree's
// variables, and stops at the first that fails, naming it.
func TestTeardownRunsItsCommandsInItsFolder(t *testing.T) {
	f := newFixture(t)
	tg := teardownOf(f.ws, `printf '%s %s' "$WISP_NAME" "$WISP_NUMBER" > first`, "exit 3", "touch never")
	err := Teardown(asUser, tg)
	if err == nil || err.Error() != "teardown command failed (exit 3): exit status 3" {
		t.Errorf("Teardown = %v, want the failing command named", err)
	}
	if b, err := os.ReadFile(filepath.Join(f.ws.Path, "first")); err != nil || string(b) != "feat 3" {
		t.Errorf("the first command wrote %q, %v; want \"feat 3\"", b, err)
	}
	if _, err := os.Stat(filepath.Join(f.ws.Path, "never")); !os.IsNotExist(err) {
		t.Errorf("a command after the failure ran: %v", err)
	}
}

// RunRenameHooks runs the after-worktree-rename commands in the worktree,
// renamed, with WISP_OLD_NAME, and no terminal input. One that fails is a
// warning on out, naming the worktree by its new name, as wisp rename has
// always said it; the rename is done. It checks task/rename on the task:
// with no caller, and for an agent outside its sub tasks, it runs nothing.
func TestRunRenameHooksWarnsOfAHookThatFails(t *testing.T) {
	f := newFixture(t)
	hooks := teardownOf(f.ws, `printf '%s %s ' "$WISP_OLD_NAME" "$WISP_NAME" > hooked; cat >> hooked`, "exit 3", "touch never")
	hooks.Env.Name = "feat-2"
	var out strings.Builder
	if err := RunRenameHooks(asUser, hooks, "feat", "feat-2", &out); err != nil {
		t.Fatalf("RunRenameHooks = %v, want a failed hook only warned of", err)
	}
	if want := "wisp: warning: backend/feat-2: after-worktree-rename command failed (exit 3): exit status 3\n"; out.String() != want {
		t.Errorf("RunRenameHooks said %q, want %q", out.String(), want)
	}
	if b, err := os.ReadFile(filepath.Join(f.ws.Path, "hooked")); err != nil || string(b) != "feat feat-2 " {
		t.Errorf("the hook wrote %q, %v; want the old name, the new, and nothing read", b, err)
	}
	if exists(filepath.Join(f.ws.Path, "never")) {
		t.Error("a hook after the failure ran")
	}

	touch := teardownOf(f.ws, "touch refused")
	if err := RunRenameHooks(context.Background(), touch, "feat", "feat-2", &out); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("RunRenameHooks with no caller = %v, want ErrNoCaller", err)
	}
	// The agent's scope holds the task, but not as a sub task of its own.
	if err := RunRenameHooks(agentOf(f.ws), touch, "feat", "feat-2", &out); err == nil {
		t.Error("RunRenameHooks for an agent of the task itself = nil, want refused")
	}
	if exists(filepath.Join(f.ws.Path, "refused")) {
		t.Error("a refused RunRenameHooks ran its hook")
	}
}
