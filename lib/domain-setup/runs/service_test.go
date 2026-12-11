package runs

import (
	"context"
	"errors"
	"os"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-setup/ports"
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
	for _, c := range []struct {
		name string
		call func(context.Context) error
	}{
		{"BeginIn", func(ctx context.Context) error { _, _, err := BeginIn(ctx, f.st.DB, f.ws); return err }},
		{"DeleteRun", func(ctx context.Context) error { return DeleteRun(ctx, f.st.DB, f.ws, id, true) }},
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
