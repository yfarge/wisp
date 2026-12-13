package archive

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
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

var (
	self   = run.Owner{PID: os.Getpid(), Started: "Fri Dec 11 09:00:00 2026"}
	asUser = actor.Actor{Kind: actor.User}
)

// fakes are the Steps wisp's command fills: CaptureSnapshot records its
// call with the caller from its context, and Archived says the task is
// archived unless resumed, or fails with archivedErr; each refuses with no
// caller as the real ones do.
type fakes struct {
	mu          sync.Mutex
	calls       []string
	resumed     bool  // Archived says the task was brought back meanwhile
	archivedErr error // Archived fails with it
}

func (f *fakes) steps() Steps {
	return Steps{
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error {
			a, ok := actor.From(ctx)
			if !ok {
				return check.ErrNoCaller
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.calls = append(f.calls, "snapshot as "+a.Kind)
			return nil
		},
		Archived: func(ctx context.Context, taskID task.ID) (bool, error) {
			if _, ok := actor.From(ctx); !ok {
				return false, check.ErrNoCaller
			}
			return !f.resumed, f.archivedErr
		},
	}
}

func (f *fakes) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// rig is a temp store, a tasks folder, and the fake Steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	tasks string
	f     *fakes
	fail  func(workflow, activity string) error
	sig   chan run.Signal
	out   bytes.Buffer // the engine's lines
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &rig{t: t, st: st, tasks: filepath.Join(root, "tasks"), f: &fakes{}, sig: make(chan run.Signal, 4)}
}

// made is a task the rig recorded, as wisp add records one: the task, a
// worktree per repo, and its session.
type made struct {
	id   task.ID
	name string
}

func (r *rig) makeTask(name string, repos ...string) made {
	r.t.Helper()
	now := time.Now().UTC()
	m := made{id: qid.NewOf[qid.Task](now), name: name}
	folder := filepath.Join(r.tasks, name)
	recs := task.NewRecords{TaskID: m.id, Name: name, Folder: folder, CreatedAt: now}
	for _, repo := range repos {
		recs.Worktrees = append(recs.Worktrees, worktree.Worktree{ID: worktree.NewID(time.Now()), Repo: "github.com/acme/" + repo,
			RepoName: repo, Name: name, Path: filepath.Join(folder, repo), CreatedAt: now})
	}
	ctx := actor.With(context.Background(), asUser)
	r.inTx(func(tx sqlite.Tx) error {
		if _, err := task.CreateRecords(ctx, tx, recs); err != nil {
			return err
		}
		return session.CreateRecord(ctx, tx, m.id.Qid(), name)
	})
	return m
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

func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(Workflow(r.f.steps())), run.Options{
		Self:    self,
		Alive:   func(o run.Owner) (bool, error) { return o == self, nil },
		Scope:   scope,
		Backoff: []time.Duration{},
		Sleep:   func(time.Duration) {},
		Out:     &r.out,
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

func input(m made) Input { return Input{TaskID: m.id, Task: m.name, Session: m.name} }

// archive starts and executes an archive of m as by.
func (r *rig) archive(by actor.Actor, m made) (run.Run, error) {
	r.t.Helper()
	e := r.engine()
	in := input(m)
	got, err := e.Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: in.Task, Input: in,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Execute(context.Background(), got.ID, r.sig)
}

// archived is whether each of m's worktrees is archived, by repo.
func (r *rig) archived(m made) map[string]bool {
	r.t.Helper()
	rows, err := r.st.DB.Query(`SELECT w.repo_name, w.archived FROM worktree w JOIN task_member m ON m.worktree_id = w.id
		WHERE m.task_id = ?`, string(m.id))
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var repo string
		var archived bool
		if err := rows.Scan(&repo, &archived); err != nil {
			r.t.Fatal(err)
		}
		out[repo] = archived
	}
	return out
}

func (r *rig) setArchived(m made, archived bool) {
	r.t.Helper()
	r.inTx(func(tx sqlite.Tx) error {
		return task.SetArchivedIn(actor.With(context.Background(), asUser), tx, m.id, archived)
	})
}

// events are the kinds of the task's events, oldest first.
func (r *rig) events(m made) []log.Event {
	r.t.Helper()
	es, err := log.Find(r.st.DB, "", "", "", m.id.Qid())
	if err != nil {
		r.t.Fatal(err)
	}
	slices.Reverse(es)
	return es
}

// tmuxServer points tmux at a server of this test's own (tmux -L), which
// no other test or run shares, and ends it, and only it, when the test
// ends.
func tmuxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-archive-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	t.Cleanup(func() {
		if err := tmux.KillServer(); err != nil && !errors.Is(err, tmux.ErrNoServer) {
			t.Errorf("ending the test's tmux server: %v", err)
		}
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label))
	})
}

// openSession starts m's session as wisp add does: named after it and
// tagged with its id ("" for no tag).
func openSession(t *testing.T, name, tag string) {
	t.Helper()
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: name, Window: "agent", Dir: "/", Format: "#{window_id}", ID: tag}); err != nil {
		t.Fatal(err)
	}
}

func TestPlan(t *testing.T) {
	p := Plan()
	var names []string
	for _, s := range p.Steps {
		names = append(names, s.Name)
	}
	if want := []string{"archive", "snapshot", "stop"}; !reflect.DeepEqual(names, want) || p.Pivot != "stop" {
		t.Errorf("steps %q, pivot %q; want %q, pivot stop", names, p.Pivot, want)
	}
}

// An archive archives every worktree of the task and records
// task_archived, as the run, snapshots the session and stops it.
func TestArchiveCompletes(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend", "frontend")
	openSession(t, "X", string(x.id))

	got, err := r.archive(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("archive = %v, state %s; want completed", err, got.State)
	}
	if want := map[string]bool{"backend": true, "frontend": true}; !reflect.DeepEqual(r.archived(x), want) {
		t.Errorf("archived %v, want %v", r.archived(x), want)
	}
	if session.Tagged(x.id.Qid()) != "" {
		t.Error("X's session still runs")
	}
	if want := []string{"snapshot as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	es := r.events(x)
	if len(es) != 1 || es[0].Kind != log.TaskArchived || es[0].Task != "X" || es[0].RunID != got.ID.Qid() || es[0].Actor.Kind != actor.User {
		t.Errorf("events %+v, want one task_archived of X by the user, naming run %s", es, got.ID)
	}
}

// A task whose session isn't running is archived with no snapshot: the
// snapshot it has is of the session as it last ran.
func TestArchivingAStoppedTaskTakesNoSnapshot(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")

	got, err := r.archive(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("archive = %v, state %s; want completed", err, got.State)
	}
	if !r.archived(x)["backend"] {
		t.Error("X isn't archived")
	}
	if len(r.f.called()) != 0 {
		t.Errorf("steps called %q, want none", r.f.called())
	}
}

// Ctrl-C before the stop, its pivot, undoes the archive: the task is no
// longer archived, and its session runs on.
func TestCancelBeforeTheStopUnarchives(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend", "frontend")
	openSession(t, "X", string(x.id))
	r.fail = func(_, name string) error {
		if name == "snapshot" {
			r.sig <- run.Cancel // Ctrl-C as the stop is about to start
		}
		return nil
	}

	got, err := r.archive(asUser, x)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("archive = %v, state %s; want cancelled", err, got.State)
	}
	if want := map[string]bool{"backend": false, "frontend": false}; !reflect.DeepEqual(r.archived(x), want) {
		t.Errorf("archived %v, want %v", r.archived(x), want)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session stopped")
	}
}

// The undo sets back only what the archive changed: a task archived
// before the run stays archived.
func TestCancelKeepsATaskArchivedBefore(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	r.setArchived(x, true)
	openSession(t, "X", string(x.id))
	r.fail = func(_, name string) error {
		if name == "snapshot" {
			r.sig <- run.Cancel
		}
		return nil
	}

	got, err := r.archive(asUser, x)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("archive = %v, state %s; want cancelled", err, got.State)
	}
	if !r.archived(x)["backend"] {
		t.Error("the undo brought back a task archived before the run")
	}
}

// A stop that fails is before the pivot: the archive is undone.
func TestAFailedStopUnarchives(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	r.fail = func(_, name string) error {
		if name == "stop" {
			return errors.New("boom")
		}
		return nil
	}

	got, err := r.archive(asUser, x)
	if err == nil || got.State != run.Failed {
		t.Fatalf("archive = %v, state %s; want failed", err, got.State)
	}
	if r.archived(x)["backend"] {
		t.Error("X is still archived")
	}
}

// A task brought back (wisp resume) while it was being archived isn't
// stopped from under you: stop finds it no longer archived, a conflict,
// and the run is undone, with the session left running.
func TestAStopFindingTheTaskResumedConflicts(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	r.f.resumed = true

	got, err := r.archive(asUser, x)
	const want = "X was resumed while it was being archived"
	if errs.CodeOf(err) != errs.Conflict || err.Error() != want || got.State != run.Failed {
		t.Fatalf("archive = %v, state %s; want %q, failed", err, got.State, want)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session stopped")
	}
	if r.archived(x)["backend"] {
		t.Error("X is archived")
	}
}

// A check that fails isn't "archived": stop fails, and the archive is
// undone.
func TestAStopThatCantTellWhetherTheTaskIsArchivedFails(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	r.f.archivedErr = errors.New("database is locked")

	got, err := r.archive(asUser, x)
	if err == nil || !strings.Contains(err.Error(), "database is locked") || got.State != run.Failed {
		t.Fatalf("archive = %v, state %s; want the check's error, failed", err, got.State)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session stopped")
	}
}

func TestEveryArchiveActivityRefusesWithoutACaller(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	in, err := json.Marshal(input(x))
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range Workflow(r.f.steps()).Activities {
		tx, err := r.st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Do(context.Background(), activity.Call{Input: in, Outputs: map[string]json.RawMessage{}, Tx: tx, Out: &r.out, Stdout: io.Discard})
		_ = tx.Rollback()
		if !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
	d := Workflow(r.f.steps()).Activities["archive"]
	tx, err := r.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, was := range []bool{false, true} {
		out, err := json.Marshal(archiveOutput{WasArchived: was})
		if err != nil {
			t.Fatal(err)
		}
		err = d.Undo(context.Background(), activity.Call{Input: in, Outputs: map[string]json.RawMessage{"archive": out}, Tx: tx, Out: &r.out, Stdout: io.Discard})
		if !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("archive's undo (was archived %v) with no caller = %v, want ErrNoCaller", was, err)
		}
	}
	_ = tx.Rollback()
	if len(r.f.called()) != 0 || session.Tagged(x.id.Qid()) == "" || r.archived(x)["backend"] {
		t.Errorf("a step ran with no caller: calls %q, session runs %v, archived %v",
			r.f.called(), session.Tagged(x.id.Qid()) != "", r.archived(x))
	}
}

// The scope table through the run: an agent may archive a sub task of its
// own, but not its own task, which is refused at the first step, before
// anything changes.
func TestAnAgentArchivesASubTaskButNotItsOwn(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	p := r.makeTask("P", "backend")
	c := r.makeTask("C", "backend")
	if _, err := r.st.DB.Exec(`UPDATE task SET parent_id = ? WHERE id = ?`, string(p.id), string(c.id)); err != nil {
		t.Fatal(err)
	}
	openSession(t, "P", string(p.id))
	openSession(t, "C", string(c.id))
	by := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(p.id)}

	got, err := r.archive(by, c)
	if err != nil || got.State != run.Completed {
		t.Fatalf("P's agent's archive of C = %v, state %s; want completed", err, got.State)
	}
	if !r.archived(c)["backend"] || session.Tagged(c.id.Qid()) != "" {
		t.Errorf("C archived %v, session runs %v; want archived and stopped", r.archived(c), session.Tagged(c.id.Qid()) != "")
	}

	got, err = r.archive(by, p)
	const refused = "agents can't archive a task: it stops every agent in the task; ask the user"
	if errs.CodeOf(err) != errs.RefusedForAgent || err.Error() != refused || got.State != run.Failed {
		t.Fatalf("P's agent's archive of P = %v, state %s; want %q, failed", err, got.State, refused)
	}
	// A local step that fails keeps nothing it did: it stays pending.
	if a := got.Activities[0]; a.Name != "archive" || a.State != activity.Pending {
		t.Errorf("%s is %s, want archive pending", a.Name, a.State)
	}
	if r.archived(p)["backend"] || session.Tagged(p.id.Qid()) == "" {
		t.Errorf("P archived %v, session runs %v; want neither changed", r.archived(p), session.Tagged(p.id.Qid()) != "")
	}
	if want := []string{"snapshot as agent"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q: C's alone", r.f.called(), want)
	}
}

// stop's probe: the stop happened once no session tagged with the task's
// id runs, and hasn't while one does. A session that only has the task's
// name may be wisp's or anyone's: unknown, saying so.
func TestStopsProbe(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	in, err := json.Marshal(input(x))
	if err != nil {
		t.Fatal(err)
	}
	c := activity.Call{Input: in}
	d := stop(r.f.steps())
	for _, step := range []struct {
		name    string
		do      func()
		want    probe.Outcome
		wantErr string
	}{
		{"no session", func() {}, probe.Happened, ""},
		{"a session of its name, untagged", func() { openSession(t, "X", "") }, probe.Unknown, "a session named X runs, but it isn't tagged with X's id"},
		{"its session, tagged", func() {
			if err := tmux.KillSession("X"); err != nil {
				t.Fatal(err)
			}
			openSession(t, "X", string(x.id))
		}, probe.NotHappened, ""},
	} {
		step.do()
		got, err := d.Probe(context.Background(), c)
		if got != step.want || (step.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), step.wantErr) {
			t.Errorf("%s: probe = %v, %v; want %v, %q", step.name, got, err, step.want, step.wantErr)
		}
	}
}

// failingTmux puts a tmux first on PATH that fails as a broken server
// would, with an error that isn't "no server running".
func failingTmux(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho 'lost server' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A tmux error isn't "no session": stop and snapshot fail on it rather
// than take the session as stopped, and stop's probe can't tell, rather
// than say it happened.
func TestStopFailsOnATmuxError(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	failingTmux(t)
	in, err := json.Marshal(input(x))
	if err != nil {
		t.Fatal(err)
	}
	c := activity.Call{Input: in, Outputs: map[string]json.RawMessage{}, Out: &r.out, Stdout: io.Discard}
	ctx := actor.With(context.Background(), asUser)
	for name, d := range map[string]activity.Def{"stop": stop(r.f.steps()), "snapshot": snapshot(r.f.steps())} {
		if _, err := d.Do(ctx, c); err == nil || !strings.Contains(err.Error(), "lost server") {
			t.Errorf("%s = %v, want tmux's error", name, err)
		}
	}
	if outcome, err := stop(r.f.steps()).Probe(context.Background(), c); outcome != probe.Unknown || err == nil || !strings.Contains(err.Error(), "lost server") {
		t.Errorf("stop's probe = %v, %v; want unknown with tmux's error", outcome, err)
	}
	if len(r.f.called()) != 0 {
		t.Errorf("steps called %q, want none", r.f.called())
	}
}
