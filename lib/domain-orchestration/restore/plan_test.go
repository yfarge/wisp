package restore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

var (
	asUser = actor.Actor{Kind: actor.User}
	live   = run.Owner{PID: 100, Started: "Mon Dec 14 09:00:00 2026"}
)

type rig struct {
	t     *testing.T
	st    *sqlite.Store
	root  string
	tasks string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &rig{t: t, st: st, root: root, tasks: filepath.Join(root, "tasks")}
}

// lost records the task name, with one worktree, as running when tmux
// died last (its snapshot's server, 100, is no longer up), active at
// minute n: the higher, the more recent.
func (r *rig) lost(name string, n int) task.ID {
	r.t.Helper()
	at := time.Date(2026, 12, 14, 9, n, 0, 0, time.UTC)
	id := qid.NewOf[qid.Task](at)
	folder := filepath.Join(r.tasks, name)
	path := filepath.Join(folder, "backend")
	if err := os.MkdirAll(path, 0o755); err != nil {
		r.t.Fatal(err)
	}
	ctx := actor.With(context.Background(), asUser)
	tx, err := r.st.DB.Begin()
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	recs := task.NewRecords{TaskID: id, Name: name, Folder: folder, CreatedAt: at, Worktrees: []worktree.Worktree{{ID: worktree.NewID(at),
		Repo: "github.com/acme/backend", RepoName: "backend", Name: name, Path: path, CreatedAt: at}}}
	if _, err := task.CreateRecords(ctx, tx, recs); err != nil {
		r.t.Fatal(err)
	}
	if err := session.CreateRecord(ctx, tx, id.Qid(), name); err != nil {
		r.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		r.t.Fatal(err)
	}
	r.snapshot(id.Qid(), at)
	return id
}

func (r *rig) snapshot(key qid.Qid, at time.Time) {
	r.t.Helper()
	if _, err := snapshot.Save(r.st, key, snapshot.Snapshot{Server: "100", Activity: at,
		Windows: []snapshot.Window{{Name: "backend:terminal"}}}); err != nil {
		r.t.Fatal(err)
	}
}

// holds stores run n of archive, in state, owned by owner, holding id.
func (r *rig) holds(id task.ID, name string, n uint64, state run.State, owner run.Owner) {
	r.t.Helper()
	rid := qidtest.ID[qid.Run](n)
	at := time.Now().UTC()
	x := run.Run{ID: rid, DisplayID: rid.DisplayID(), Workflow: "archive", Version: 1, TaskID: id.Qid(), Task: name,
		Caller: asUser, State: state, Owner: owner, StartedAt: at, UpdatedAt: at,
		Activities: []activity.Row{{Seq: 1, Name: "archive", Kind: activity.Local, State: activity.Started, StartedAt: at}}}
	if err := run.Insert(r.st.DB, x); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) plan(by actor.Actor) (Plan, error) {
	alive := func(o run.Owner) (bool, error) { return o == live, nil }
	return PlanOf(actor.With(context.Background(), by), r.st, Config{Task: taskconfig.Section{TasksDir: r.tasks}}, alive)
}

// The plan is the sessions tmux lost, most recently active first. A task
// a parked run holds, or one a live process runs, is skipped, saying so;
// one a run cut short holds stays, for its resume to finish that run
// first. One in the old layout is skipped until wisp migrate moves it.
func TestThePlanSkipsHeldAndOldLayoutTasks(t *testing.T) {
	r := newRig(t)
	older := r.lost("older", 1)
	r.lost("newer", 3)
	cut := r.lost("cut", 2)
	parked := r.lost("parked", 4)
	busy := r.lost("busy", 5)
	r.holds(cut, "cut", 1, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
	r.holds(parked, "parked", 2, run.Parked, run.Owner{})
	r.holds(busy, "busy", 3, run.Running, live)
	oldW := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(r.root, "old", "backend", "feat"), CreatedAt: time.Now()}
	if err := os.MkdirAll(oldW.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	tasktest.MustAddOldLayout(t, r.st, oldW)
	if _, err := r.st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, ?)`, string(oldW.TaskID), string(oldW.TaskID), oldW.Qualified()); err != nil {
		t.Fatal(err)
	}
	r.snapshot(oldW.TaskID.Qid(), time.Date(2026, 12, 14, 9, 6, 0, 0, time.UTC))

	got, err := r.plan(asUser)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range got.Tasks {
		names = append(names, x.Name)
	}
	if want := []string{"newer", "cut", "older"}; !reflect.DeepEqual(names, want) {
		t.Errorf("tasks %q, want %q", names, want)
	}
	if got.Tasks[2].ID != older {
		t.Errorf("older's id = %s, want %s", got.Tasks[2].ID, older)
	}
	held := []string{
		fmt.Sprintf("parked has a parked archive run: wisp workflow show %s", qidtest.ID[qid.Run](2).DisplayID()),
		fmt.Sprintf("busy is busy: archive run %s (pid 100)", qidtest.ID[qid.Run](3).DisplayID()),
	}
	if parked > busy {
		held[0], held[1] = held[1], held[0]
	}
	want := append(held, "backend/feat is in the old layout: run wisp migrate first")
	if !reflect.DeepEqual(got.Skipped, want) {
		t.Errorf("skipped %q, want %q", got.Skipped, want)
	}
}

// A worktree gone from disk skips its task, saying which.
func TestThePlanSkipsATaskWhoseWorktreeIsGone(t *testing.T) {
	r := newRig(t)
	r.lost("gone", 1)
	if err := os.RemoveAll(filepath.Join(r.tasks, "gone", "backend")); err != nil {
		t.Fatal(err)
	}
	got, err := r.plan(asUser)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 0 || !reflect.DeepEqual(got.Skipped, []string{"gone: worktree gone (backend/gone)"}) {
		t.Errorf("plan %+v, want gone skipped", got)
	}
}

// wisp resume --all restores every task, not only an agent's sub tasks:
// an agent's plan is refused (task/resume).
func TestAnAgentsPlanIsRefused(t *testing.T) {
	r := newRig(t)
	id := r.lost("mine", 1)
	_, err := r.plan(actor.Actor{Kind: actor.Agent, Task: "mine", TaskID: string(id)})
	if errs.CodeOf(err) != errs.RefusedForAgent {
		t.Errorf("an agent's plan = %v, want refused", err)
	}
}

func TestSkipLineNamesTheTaskOnce(t *testing.T) {
	for _, c := range []struct{ err, want string }{
		{"a has a parked add run: wisp workflow show x", "a has a parked add run: wisp workflow show x"},
		{"database is locked", "a: database is locked"},
		{"ab has a parked add run", "a: ab has a parked add run"},
	} {
		if got := SkipLine("a", fmt.Errorf("%s", c.err)); got != c.want {
			t.Errorf("SkipLine(%q) = %q, want %q", c.err, got, c.want)
		}
	}
}
