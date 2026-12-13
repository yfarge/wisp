package remove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

var (
	self   = run.Owner{PID: os.Getpid(), Started: "Fri Dec 11 09:00:00 2026"}
	asUser = actor.Actor{Kind: actor.User}
)

// fakes are the Steps wisp's command fills: each records its call with
// the caller from its context, refusing with no caller as the real ones
// do. With tmux, ResumeSession starts the task's session again, tagged
// with its id, and OpenRepoWindows opens a repo:terminal window in it,
// on the test's own server (tmuxServer).
type fakes struct {
	mu    sync.Mutex
	calls []string
	tmux  bool
	names map[task.ID]string // each task's session name, for ResumeSession
}

func (f *fakes) call(ctx context.Context, format string, args ...any) error {
	a, ok := actor.From(ctx)
	if !ok {
		return check.ErrNoCaller
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...)+" as "+a.Kind)
	return nil
}

func (f *fakes) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakes) steps() Steps {
	return Steps{
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error { return f.call(ctx, "snapshot") },
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := f.call(ctx, "resume"); err != nil {
				return err
			}
			if !f.tmux {
				return nil
			}
			_, err := tmux.NewSession(tmux.NewSessionOptions{Name: f.names[taskID], Window: "agent", Dir: "/",
				Format: "#{window_id}", ID: string(taskID)})
			return err
		},
		OpenRepoWindows: func(ctx context.Context, taskID task.ID, repo string) error {
			if err := f.call(ctx, "open %s windows", repo); err != nil {
				return err
			}
			if !f.tmux {
				return nil
			}
			_, err := tmux.NewWindow(session.Tagged(taskID.Qid()), repo+":terminal", "/", "#{window_id}")
			return err
		},
		Purge: func(ctx context.Context) error { return f.call(ctx, "purge") },
	}
}

// rig is a temp store, two clones with a remote (backend and frontend, on
// main, pushed), a tasks folder, and the fake Steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	root  string
	tasks string
	repos map[string]string // name: the main checkout
	f     *fakes
	fail  func(workflow, activity string) error
	sig   chan run.Signal
	out   bytes.Buffer // the engine's lines
	// stdout is what the command prints as its result: in wispd, the run's
	// watchers' stdout.
	stdout bytes.Buffer
	// backoff is the waits between tries; none: a failure isn't tried
	// again.
	backoff []time.Duration
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{t: t, st: st, root: root, tasks: filepath.Join(root, "tasks"), repos: map[string]string{},
		f: &fakes{names: map[task.ID]string{}}, sig: make(chan run.Signal, 4), backoff: []time.Duration{}}
	for _, name := range []string{"backend", "frontend"} {
		_, clone, _ := gittest.RemoteRepos(t)
		r.repos[name] = clone
	}
	return r
}

// made is a task the rig made, as wisp add makes one: its records, its
// session row, a port block, a worktree per repo on a branch of its name,
// a setup run with a log for each, and its settings.
type made struct {
	id        task.ID
	name      string
	folder    string
	worktrees map[string]worktree.Worktree // by repo name
}

func (r *rig) makeTask(name string, repos ...string) made {
	r.t.Helper()
	now := time.Now().UTC()
	m := made{id: qid.NewOf[qid.Task](now), name: name, folder: filepath.Join(r.tasks, name), worktrees: map[string]worktree.Worktree{}}
	recs := task.NewRecords{TaskID: m.id, Name: name, Folder: m.folder, CreatedAt: now}
	for _, repo := range repos {
		w := worktree.Worktree{ID: worktree.NewID(time.Now()), Repo: "github.com/acme/" + repo, RepoName: repo, Name: name,
			Path: filepath.Join(m.folder, repo), CreatedAt: now}
		recs.Worktrees = append(recs.Worktrees, w)
		gittest.Run(r.t, r.repos[repo], "worktree", "add", "-q", "-b", name, w.Path, "main")
	}
	ctx := actor.With(context.Background(), asUser)
	r.inTx(func(tx sqlite.Tx) error {
		if _, err := task.CreateRecords(ctx, tx, recs); err != nil {
			return err
		}
		if err := session.CreateRecord(ctx, tx, m.id.Qid(), name); err != nil {
			return err
		}
		rows, err := worktree.ForIDs(tx, worktreeIDs(recs.Worktrees))
		if err != nil {
			return err
		}
		for _, w := range recs.Worktrees {
			m.worktrees[w.RepoName] = rows[w.ID]
			tg := runs.Target{ID: w.ID, TaskID: m.id.Qid(), Label: w.Qualified(), Path: w.Path, Logs: runs.LogDir(r.st)}
			if _, _, err := runs.BeginIn(ctx, tx, &tg); err != nil {
				return err
			}
		}
		return nil
	})
	for _, w := range m.worktrees {
		files, err := runs.LogFiles(r.st, w.ID)
		if err != nil {
			r.t.Fatal(err)
		}
		for _, f := range files {
			write(r.t, f, "setup's output")
		}
	}
	write(r.t, filepath.Join(m.folder, ".claude", "settings.json"), "{}\n")
	r.f.names[m.id] = name
	return m
}

func worktreeIDs(ws []worktree.Worktree) []worktree.ID {
	var ids []worktree.ID
	for _, w := range ws {
		ids = append(ids, w.ID)
	}
	return ids
}

func (r *rig) inTx(f func(tx sqlite.Tx) error) {
	r.t.Helper()
	tx, err := r.st.DB.Begin()
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := f(tx); err != nil {
		r.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		r.t.Fatal(err)
	}
}

// input is the remove of m's repos, read as wisp remove reads it: the
// whole task when they are all its repos.
func (r *rig) input(m made, repos ...string) Input {
	r.t.Helper()
	in := Input{
		TaskID: m.id, Task: m.name, Folder: m.folder, Session: m.name, TaskGoes: len(repos) == len(m.worktrees),
		TrashDir: filepath.Join(r.tasks, ".trash"), PurgeLog: filepath.Join(r.root, "state", "logs", "purge.log"), BaseRef: "main",
	}
	for _, repo := range repos {
		w := m.worktrees[repo]
		logs, err := runs.LogFiles(r.st, w.ID)
		if err != nil {
			r.t.Fatal(err)
		}
		in.Targets = append(in.Targets, Target{
			Worktree: w, Address: m.name + "/" + repo, RepoDir: r.repos[repo], Branch: m.name, TeardownDir: w.Path,
			Env: scripts.Env{Name: m.name, Repo: repo, WorktreePath: w.Path, SessionName: m.name}, Logs: logs,
		})
	}
	all, err := worktree.List(r.st.DB)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, w := range all {
		if !slices.ContainsFunc(in.Targets, func(t Target) bool { return t.Worktree.ID == w.ID }) {
			in.Others = append(in.Others, w.Path)
		}
	}
	return in
}

// engine runs remove with the fakes.
func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(Workflow(r.f.steps())), run.Options{
		Self:    self,
		Alive:   func(o run.Owner) (bool, error) { return o == self, nil },
		Scope:   scope,
		Backoff: r.backoff,
		Sleep:   func(time.Duration) {},
		Out:     &r.out,
		Stdout:  &r.stdout,
		Fail:    r.fail,
	})
}

func scope(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
	if a.Kind != actor.Agent || a.TaskID == "" {
		return actor.Scope{}, nil
	}
	id, err := task.ParseID(a.TaskID)
	if err != nil {
		return actor.Scope{}, err
	}
	return subtasks.Scope(q, id)
}

// remove starts and executes a remove of in as by.
func (r *rig) remove(by actor.Actor, in Input) (run.Run, error) {
	r.t.Helper()
	e := r.engine()
	got, err := e.Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: in.Task, Input: in,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Execute(context.Background(), got.ID, r.sig)
}

func (r *rig) count(q string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// trashed are the entries in the rig's trash.
func (r *rig) trashed() []string {
	r.t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.tasks, ".trash"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// kept fails the test unless m's worktrees in repos and their records
// are all as they were.
func (r *rig) kept(m made, repos ...string) {
	r.t.Helper()
	for _, repo := range repos {
		w := m.worktrees[repo]
		if !worktree.IsLinked(w.Path) {
			r.t.Errorf("%s's worktree is gone", repo)
		}
		if n := r.count("SELECT count(*) FROM worktree WHERE id = ?", string(w.ID)); n != 1 {
			r.t.Errorf("%s's record is gone", repo)
		}
	}
	if n := r.count("SELECT count(*) FROM task WHERE id = ?", string(m.id)); n != 1 {
		r.t.Error("the task's record is gone")
	}
	if !exists(m.folder) {
		r.t.Error("the task's folder is gone")
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func stepNames(p run.Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.Name)
	}
	return out
}

// events are the kinds of the task's events, oldest first, with each
// one's repo.
func (r *rig) events(id task.ID) []log.Event {
	r.t.Helper()
	es, err := log.Find(r.st.DB, "", "", "", id.Qid())
	if err != nil {
		r.t.Fatal(err)
	}
	slices.Reverse(es)
	return es
}

func TestPlan(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	one := r.input(x, "frontend")
	whole := r.input(x, "backend", "frontend")
	branches := whole
	branches.DeleteBranch = true

	for _, c := range []struct {
		name  string
		in    Input
		want  []string
		pivot string
	}{
		{"one worktree of two", one, []string{"teardown:frontend", "stop", "trash:frontend", "forget:frontend",
			"logs:frontend", "purge", "records:frontend"}, "trash:frontend"},
		{"a whole task of two", whole, []string{"teardown:backend", "teardown:frontend", "stop", "trash:backend",
			"trash:frontend", "forget:backend", "forget:frontend", "logs:backend", "logs:frontend", "listeners",
			"folder", "purge", "records:backend", "records:frontend"}, "trash:backend"},
		{"with --delete-branch", branches, []string{"teardown:backend", "teardown:frontend", "stop", "trash:backend",
			"trash:frontend", "forget:backend", "forget:frontend", "branch:backend", "branch:frontend", "logs:backend",
			"logs:frontend", "listeners", "folder", "purge", "records:backend", "records:frontend"}, "trash:backend"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := Plan(c.in)
			if got := stepNames(p); !reflect.DeepEqual(got, c.want) {
				t.Errorf("steps %q\nwant  %q", got, c.want)
			}
			if p.Pivot != c.pivot {
				t.Errorf("pivot %q, want %q", p.Pivot, c.pivot)
			}
		})
	}
}

func TestRemoveCompletes(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	r.inTx(func(tx sqlite.Tx) error { _, _, err := ports.Take(tx, x.id.Qid(), time.Now()); return err })
	in := r.input(x, "backend", "frontend")
	in.DeleteBranch = true

	got, err := r.remove(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	for table, where := range map[string]string{
		"task": "id = ?", "task_member": "task_id = ?", "session": "id = ?", "port_block": "task_id = ?",
	} {
		if n := r.count("SELECT count(*) FROM "+table+" WHERE "+where, string(x.id)); n != 0 {
			t.Errorf("%d %s rows of X left, want none", n, table)
		}
	}
	for repo, w := range x.worktrees {
		if n := r.count("SELECT count(*) FROM worktree WHERE id = ?", string(w.ID)); n != 0 {
			t.Errorf("%s's record is still there", repo)
		}
		if exists(w.Path) || strings.Contains(gittest.Run(t, r.repos[repo], "worktree", "list"), w.Path) {
			t.Errorf("%s's worktree is still there, or git still lists it", repo)
		}
		if gittest.Run(t, r.repos[repo], "branch", "--list", "X") != "" {
			t.Errorf("%s's branch X, merged, is still there", repo)
		}
		for _, f := range in.Targets[slices.IndexFunc(in.Targets, func(t Target) bool { return t.Worktree.ID == w.ID })].Logs {
			if exists(f) {
				t.Errorf("%s's setup file %s is still there", repo, f)
			}
		}
	}
	if n := r.count("SELECT count(*) FROM setup_run"); n != 0 {
		t.Errorf("%d setup runs left, want none", n)
	}
	if exists(x.folder) {
		t.Error("X's folder is still there")
	}
	if trashed := r.trashed(); len(trashed) != 2 {
		t.Errorf("the trash holds %q, want both worktrees", trashed)
	}
	var kinds []string
	for _, e := range r.events(x.id) {
		kinds = append(kinds, strings.TrimSpace(e.Kind+" "+e.Repo))
		if e.RunID != got.ID.Qid() {
			t.Errorf("%s names run %q, want %q", e.Kind, e.RunID, got.ID)
		}
	}
	if want := []string{"worktree_removed backend", "worktree_removed frontend", "task_removed"}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("events %q, want %q", kinds, want)
	}
	if want := []string{"purge as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q: no session ran", r.f.called(), want)
	}
	for _, line := range []string{"wisp: deleted branch X\n", "wisp: removed X/backend\n", "wisp: removed X/frontend\n",
		"wisp: deleting its files in the background (log: "} {
		if !strings.Contains(r.stdout.String(), line) {
			t.Errorf("stdout = %q, want %q in it", r.stdout.String(), line)
		}
	}
}

// One worktree of two goes; the task, its session, its other worktree and
// its folder stay.
func TestRemovingOneWorktreeKeepsTheTask(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	in := r.input(x, "frontend")

	got, err := r.remove(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	r.kept(x, "backend")
	if n := r.count("SELECT count(*) FROM session WHERE id = ?", string(x.id)); n != 1 {
		t.Error("X's session record went")
	}
	if exists(x.worktrees["frontend"].Path) || r.count("SELECT count(*) FROM worktree WHERE id = ?", string(x.worktrees["frontend"].ID)) != 0 {
		t.Error("frontend's worktree or record is still there")
	}
	var kinds []string
	for _, e := range r.events(x.id) {
		kinds = append(kinds, strings.TrimSpace(e.Kind+" "+e.Repo))
	}
	if want := []string{"worktree_removed frontend"}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("events %q, want %q", kinds, want)
	}
}

// A teardown that fails stops the remove before anything else changes,
// as wisp remove always has: nothing is undone, nothing is removed.
func TestAFailedTeardownUndoesNothingAndKeepsTheWorktree(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	in := r.input(x, "backend", "frontend")
	in.Targets[0].Teardown = []string{"exit 3"}

	got, err := r.remove(asUser, in)
	if err == nil || err.Error() != "teardown command failed (exit 3): exit status 3" || got.State != run.Failed {
		t.Fatalf("remove = %v, state %s; want teardown's failure, failed", err, got.State)
	}
	if a := got.Activities[0]; a.Name != "teardown:backend" || a.State != activity.Failed {
		t.Errorf("%s is %s, want teardown:backend failed", a.Name, a.State)
	}
	for _, a := range got.Activities[1:] {
		if a.State != activity.Pending {
			t.Errorf("%s is %s, want pending", a.Name, a.State)
		}
	}
	r.kept(x, "backend", "frontend")
	if len(r.trashed()) != 0 || len(r.f.called()) != 0 {
		t.Errorf("trash %q, steps called %q; want neither", r.trashed(), r.f.called())
	}
}

// Past the pivot nothing is undone: a failure parks the run, and the
// worktree stays in the trash for the resume to finish with.
func TestAFailureAfterTheTrashParks(t *testing.T) {
	r := newRig(t)
	r.backoff = []time.Duration{0, 0}
	x := r.makeTask("X", "backend")
	in := r.input(x, "backend")
	tries := 0
	r.fail = func(_, name string) error {
		if name == "records:backend" {
			tries++
			return errors.New("failpoint: remove/records:backend failed")
		}
		return nil
	}

	got, err := r.remove(asUser, in)
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, "failpoint") {
		t.Fatalf("remove = %v, state %s, reason %q; want parked with the failpoint's error", err, got.State, got.Reason)
	}
	if tries != 3 {
		t.Errorf("records:backend tried %d times, want 3", tries)
	}
	if exists(x.worktrees["backend"].Path) || len(r.trashed()) != 1 {
		t.Errorf("worktree there %v, trash %q; want it in the trash", exists(x.worktrees["backend"].Path), r.trashed())
	}
	if n := r.count("SELECT count(*) FROM worktree WHERE id = ?", string(x.worktrees["backend"].ID)); n != 1 {
		t.Error("backend's record went, though records failed")
	}
}

func TestEveryRemoveActivityRefusesWithoutACaller(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	in := r.input(x, "backend")
	in.DeleteBranch = true
	marker := filepath.Join(r.root, "torn-down")
	in.Targets[0].Teardown = []string{"touch " + marker}
	args, err := json.Marshal(stepArgs{In: in, Repo: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range Workflow(r.f.steps()).Activities {
		tx, err := r.st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Do(context.Background(), activity.Call{Args: args, Outputs: map[string]json.RawMessage{}, Tx: tx, Out: &r.out, Stdout: io.Discard})
		_ = tx.Rollback()
		if !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
	if len(r.f.called()) != 0 || exists(marker) {
		t.Errorf("a step ran with no caller: calls %q, teardown ran %v", r.f.called(), exists(marker))
	}
	r.kept(x, "backend")
	if gittest.Run(t, r.repos["backend"], "branch", "--list", "X") == "" {
		t.Error("the branch went")
	}
}

// An agent may not remove its own task, though it may remove a worktree
// its task's agents added: the run is refused at teardown, before
// anything changes, not half way, where records would refuse it.
func TestAnAgentsRemoveOfItsOwnTaskIsRefusedBeforeTeardown(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	by := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.id)}
	if _, err := r.st.DB.Exec(`UPDATE worktree SET added_by = json_object('kind', 'agent', 'task_id', ?) WHERE id = ?`,
		string(x.id), string(x.worktrees["backend"].ID)); err != nil {
		t.Fatal(err)
	}
	in := r.input(x, "backend")
	in.Targets[0].Worktree.AddedBy = worktree.AddedBy{Kind: actor.Agent, TaskID: string(x.id)}
	marker := filepath.Join(r.root, "torn-down")
	in.Targets[0].Teardown = []string{"touch " + marker}

	got, err := r.remove(by, in)
	const refused = "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"
	if errs.CodeOf(err) != errs.RefusedForAgent || err.Error() != refused || got.State != run.Failed {
		t.Fatalf("remove = %v, state %s; want %q, failed", err, got.State, refused)
	}
	if a := got.Activities[0]; a.Name != "teardown:backend" || a.State != activity.Failed {
		t.Errorf("%s is %s, want teardown:backend failed", a.Name, a.State)
	}
	if exists(marker) {
		t.Error("teardown ran")
	}
	r.kept(x, "backend")
}

// An agent may remove a sub task of its own whole. Its scope is worked
// out again before each step, and holds the sub task only while the sub
// task's records do, so the records go last: a step after them would be
// refused.
func TestAnAgentRemovesItsSubTaskWhole(t *testing.T) {
	r := newRig(t)
	p := r.makeTask("P", "backend")
	c := r.makeTask("C", "backend", "frontend")
	if _, err := r.st.DB.Exec(`UPDATE task SET parent_id = ? WHERE id = ?`, string(p.id), string(c.id)); err != nil {
		t.Fatal(err)
	}
	by := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(p.id)}

	got, err := r.remove(by, r.input(c, "backend", "frontend"))
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	if n := r.count(`SELECT count(*) FROM task WHERE id = ?`, string(c.id)); n != 0 {
		t.Error("C's task row is still there")
	}
	if exists(c.folder) {
		t.Error("C's folder is still there")
	}
	r.kept(p, "backend")
}

// listeners looks for the task's servers in its folder, each worktree's
// path, and each worktree's trash entry: by the time it runs, a server
// started in a worktree runs in the entry trash moved it to. A trash step
// a probe found done has no output: its entries are those in the trash
// named for the worktree's repo and name, followed by trash's stamp.
func TestListenersLookInTheTrashEntries(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	in := r.input(x, "backend", "frontend")
	backendEntry := filepath.Join(in.TrashDir, "backend-X-20261211-090000")
	for _, name := range []string{"frontend-X-20261211-090001", "frontend-X-20261211-090001-2",
		"frontend-X-2-20261211-090002", "frontend-Xy-20261211-090003", "backend-Y-20261211-090004"} {
		if err := os.MkdirAll(filepath.Join(in.TrashDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out, err := json.Marshal(trashOutput{Entry: backendEntry})
	if err != nil {
		t.Fatal(err)
	}
	c := activity.Call{Outputs: map[string]json.RawMessage{"trash:backend": out}}

	got, err := listenerFolders(c, in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{x.folder,
		x.worktrees["backend"].Path, backendEntry,
		x.worktrees["frontend"].Path, filepath.Join(in.TrashDir, "frontend-X-20261211-090001"),
		filepath.Join(in.TrashDir, "frontend-X-20261211-090001-2")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders\n%q\nwant\n%q", got, want)
	}
}
