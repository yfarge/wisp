package migrate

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
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

var (
	self   = run.Owner{PID: os.Getpid(), Started: "Fri Dec 11 09:00:00 2026"}
	asUser = actor.Actor{Kind: actor.User}
)

// fakes are the Steps wisp's command fills: each records its call with
// the caller from its context, refusing with no caller as the real ones
// do. ClientsOn gives clients. With tmux, ResumeSession starts the task's
// session again, tagged with its id, on the test's own server
// (tmuxServer). Settings writes the settings file, as the real one does.
type fakes struct {
	mu      sync.Mutex
	calls   []string
	tmux    bool
	names   map[task.ID]string // each task's session name, for ResumeSession
	clients []string           // the terminals on a session
	broken  string             // a terminal closed since: switching it fails
}

// switchTo records a switch of clients, or fails, as tmux does, for the
// broken terminal.
func (f *fakes) switchTo(ctx context.Context, clients []string, format string, args ...any) error {
	if _, ok := actor.From(ctx); ok && f.broken != "" && slices.Contains(clients, f.broken) {
		return fmt.Errorf("can't find client: %s", f.broken)
	}
	return f.call(ctx, format, args...)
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
		ClientsOn:       func(string) []string { return f.clients },
		SwitchAway: func(ctx context.Context, client string) error {
			return f.switchTo(ctx, []string{client}, "away %s", client)
		},
		SwitchBack: func(ctx context.Context, clients []string, session string) error {
			return f.switchTo(ctx, clients, "back %s to %s", strings.Join(clients, ","), session)
		},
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
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to, folder string) error {
			return f.call(ctx, "links")
		},
		Settings: func(ctx context.Context, taskID task.ID, folder string) error {
			if err := f.call(ctx, "settings in %s", filepath.Base(folder)); err != nil {
				return err
			}
			file := filepath.Join(folder, ".claude", "settings.json")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return err
			}
			return os.WriteFile(file, []byte("{}\n"), 0o644)
		},
	}
}

// rig is a temp store, two clones with a remote (mobile and tools,
// on main), an old root, a tasks folder, and the fake Steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	root  string
	tasks string
	old   string
	repos map[string]string // name: the main checkout
	f     *fakes
	fail  func(workflow, activity string) error
	out   bytes.Buffer // the engine's lines
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{t: t, st: st, root: root, tasks: filepath.Join(root, "tasks"), old: filepath.Join(root, "old"),
		repos: map[string]string{}, f: &fakes{names: map[task.ID]string{}}}
	for _, name := range []string{"mobile", "tools"} {
		_, clone, _ := gittest.RemoteRepos(t)
		r.repos[name] = clone
	}
	return r
}

func (r *rig) config() Config {
	return Config{TasksDir: r.tasks, OldRoot: r.old, AgentWindow: func(w string) bool { return w == "agent" }, Store: r.st}
}

// made is a record of the old layout the rig made: a lone worktree, or a
// task whose folder holds a worktree per repo.
type made struct {
	id     task.ID
	name   string // the task's name: repo/name for a lone worktree
	folder string // the task's folder: the worktree itself for a lone one
	paths  map[string]string
}

// lone records a lone worktree of repo at old/<repo>/<name>, on a branch
// of its name, as the old layout made one: its own task, named
// <repo>/<name>, whose folder is the worktree.
func (r *rig) lone(repo, name string) made {
	r.t.Helper()
	path := filepath.Join(r.old, repo, name)
	gittest.Run(r.t, r.repos[repo], "worktree", "add", "-q", "-b", name, path, "main")
	return r.record(repo+"/"+name, path, map[string]string{repo: path})
}

// oldTask records a task of the old layout at old/<name>, with a worktree
// of each repo in it.
func (r *rig) oldTask(name string, repos ...string) made {
	r.t.Helper()
	folder := filepath.Join(r.old, name)
	ps := map[string]string{}
	for _, repo := range repos {
		ps[repo] = filepath.Join(folder, repo)
		gittest.Run(r.t, r.repos[repo], "worktree", "add", "-q", "-b", name, ps[repo], "main")
	}
	return r.record(name, folder, ps)
}

func (r *rig) record(name, folder string, ps map[string]string) made {
	r.t.Helper()
	now := time.Now().UTC()
	m := made{name: name, folder: folder, paths: ps}
	r.inTx(func(tx sqlite.Tx) error {
		id, err := task.Create(tx, name, folder, now)
		if err != nil {
			return err
		}
		m.id = id
		for repo, p := range ps {
			w := worktree.Worktree{Repo: "github.com/acme/" + repo, RepoName: repo, Name: filepath.Base(name), Path: p, CreatedAt: now}
			if err := worktree.Insert(tx, &w); err != nil {
				return err
			}
			if err := members.Add(tx, id, w.ID); err != nil {
				return err
			}
		}
		_, err = session.Create(tx, id.Qid(), name)
		return err
	})
	r.f.names[m.id] = name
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

// engine runs migrate with the fakes.
func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(Workflow(r.config(), r.f.steps())), run.Options{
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

// start starts a migrate of m under the name to, as by.
func (r *rig) start(by actor.Actor, m made, to string, clients ...string) run.Run {
	r.t.Helper()
	return r.startIn(by, m, Input{TaskID: m.id, Name: to, Clients: clients})
}

// startIn starts a migrate of m with the input in, as by.
func (r *rig) startIn(by actor.Actor, m made, in Input) run.Run {
	r.t.Helper()
	got, err := r.engine().Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(), LockKey: string(m.id), TaskID: m.id.Qid(), Task: m.name, Input: in,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// migrate starts a migrate of m under the name to, as by, and executes it.
func (r *rig) migrate(by actor.Actor, m made, to string, clients ...string) (run.Run, error) {
	r.t.Helper()
	return r.execute(r.start(by, m, to, clients...))
}

func (r *rig) execute(got run.Run) (run.Run, error) {
	return r.engine().Execute(context.Background(), got.ID, nil)
}

// cutShort leaves got as a process stopped during move leaves it: stop
// done (stopping nothing), move started.
func (r *rig) cutShort(got run.Run) {
	r.t.Helper()
	for _, q := range []string{
		`UPDATE workflow_activity SET state = 'done', output = '{"stopped":false}' WHERE run_id = ? AND name = 'stop'`,
		"UPDATE workflow_activity SET state = 'started', attempts = 1 WHERE run_id = ? AND name = 'move'",
	} {
		if _, err := r.st.DB.Exec(q, string(got.ID)); err != nil {
			r.t.Fatal(err)
		}
	}
}

// moved fails the test unless m's worktrees are in the tasks folder under
// the name to, git has each there, and the records say so.
func (r *rig) moved(m made, to string) {
	r.t.Helper()
	folder := filepath.Join(r.tasks, to)
	t, err := task.GetTask(r.st, m.id)
	if err != nil || t.Name != to || t.Folder != folder {
		r.t.Errorf("task after the move = %+v (%v), want %s in %s", t, err, to, folder)
	}
	ws, err := task.Members(r.st, m.id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, w := range ws {
		want := filepath.Join(folder, w.RepoName)
		if w.Path != want {
			r.t.Errorf("%s's record is at %s, want %s", w.RepoName, w.Path, want)
		}
		if got := worktree.LinkedAt(want); got != probe.Happened {
			r.t.Errorf("%s: git has it there: %s, want %s", want, got, probe.Happened)
		}
		if exists(m.paths[w.RepoName]) {
			r.t.Errorf("%s is still there", m.paths[w.RepoName])
		}
	}
	if s, err := session.Get(r.st, m.id.Qid()); err != nil || s.Name != to {
		r.t.Errorf("session after the move = %+v (%v), want it named %s", s, err, to)
	}
}

// kept fails the test unless m's worktrees, git's record of them, and
// m's records are where they were, and nothing is in the tasks folder.
func (r *rig) kept(m made) {
	r.t.Helper()
	t, err := task.GetTask(r.st, m.id)
	if err != nil || t.Name != m.name || t.Folder != m.folder {
		r.t.Errorf("task = %+v (%v), want %s in %s as it was", t, err, m.name, m.folder)
	}
	for repo, p := range m.paths {
		if got := worktree.LinkedAt(p); got != probe.Happened {
			r.t.Errorf("%s's worktree: git has it at %s: %s, want %s", repo, p, got, probe.Happened)
		}
	}
	ws, err := task.Members(r.st, m.id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, w := range ws {
		if w.Path != m.paths[w.RepoName] {
			r.t.Errorf("%s's record is at %s, want %s", w.RepoName, w.Path, m.paths[w.RepoName])
		}
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func (r *rig) activity(got run.Run, name string) activity.Row {
	r.t.Helper()
	for _, a := range got.Activities {
		if a.Name == name {
			return a
		}
	}
	r.t.Fatalf("the run has no %s", name)
	return activity.Row{}
}

// tmuxServer points tmux at a server of this test's own (tmux -L), which
// no other test or run shares, and ends it, and only it, when the test
// ends. The fakes then start real sessions.
func tmuxServer(t *testing.T, r *rig) {
	t.Helper()
	label := fmt.Sprintf("wisp-migrate-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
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
	r.f.tmux = true
}

// openSession starts m's session as wisp does: named after it, tagged
// with its id.
func (r *rig) openSession(m made) {
	r.t.Helper()
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: m.name, Window: "agent", Dir: m.folder,
		Format: "#{window_id}", ID: string(m.id)}); err != nil {
		r.t.Fatal(err)
	}
}

// Decision 20: every task's migrate plans the same seven steps, which
// migration 20 writes for a migrate cut short before runs; records is
// the pivot.
func TestPlanIsTheSameSevenSteps(t *testing.T) {
	p := Plan()
	var names []string
	for _, s := range p.Steps {
		names = append(names, s.Name)
		if s.Args != nil {
			t.Errorf("%s has args %v; a step reads the run's input", s.Name, s.Args)
		}
	}
	if want := []string{"stop", "move", "repair", "links", "records", "settings", "rebuild"}; !reflect.DeepEqual(names, want) {
		t.Errorf("steps %q, want %q", names, want)
	}
	if p.Pivot != "records" {
		t.Errorf("pivot %q, want records", p.Pivot)
	}
	acts := Workflow(Config{}, Steps{}).Activities
	for name, want := range map[string]activity.Kind{
		"stop": activity.Checked, "move": activity.Checked, "repair": activity.Checked, "links": activity.Unchecked,
		"records": activity.Local, "settings": activity.Checked, "rebuild": activity.Checked,
	} {
		d, ok := acts[name]
		if !ok || d.Kind != want {
			t.Errorf("%s is %s (registered %v), want %s", name, d.Kind, ok, want)
		}
		if d.Kind == activity.Checked && d.Probe == nil {
			t.Errorf("%s is checked with no probe", name)
		}
	}
	if !acts["links"].BestEffort || len(acts) != 7 {
		t.Errorf("links best effort %v, %d activities; want best effort, seven", acts["links"].BestEffort, len(acts))
	}
}

// A lone worktree of the old layout becomes a task of its own name, its
// one worktree in <tasks>/<name>/<repo>; its repo's folder in the old
// root goes once empty.
func TestMigrateMovesALoneWorktree(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")

	got, err := r.migrate(asUser, m, "feat")
	if err != nil || got.State != run.Completed {
		t.Fatalf("migrate = %v, state %s; want completed", err, got.State)
	}
	r.moved(m, "feat")
	if exists(filepath.Join(r.old, "mobile")) {
		t.Error("the old root's mobile folder, empty, is still there")
	}
	if !exists(filepath.Join(r.tasks, "feat", ".claude", "settings.json")) {
		t.Error("no settings in the task's folder")
	}
	if want := []string{"links as user", "settings in feat as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q: no session ran", r.f.called(), want)
	}
	es, err := log.Find(r.st.DB, "", "", "", m.id.Qid())
	if err != nil || len(es) != 1 {
		t.Fatalf("events = %+v, %v; want the migrated one", es, err)
	}
	e := es[0]
	want := map[string]any{"from": "mobile/feat", "from_folder": m.folder, "to_folder": filepath.Join(r.tasks, "feat", "mobile")}
	if e.Kind != log.Migrated || e.Task != "feat" || e.RunID != got.ID.Qid() || !reflect.DeepEqual(e.Detail, want) {
		t.Errorf("event = %+v, want migrated of feat by the run, with %v", e, want)
	}
}

// A task of the old layout moves whole, its folder to <tasks>/<name>.
func TestMigrateMovesATaskFolder(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile", "tools")

	got, err := r.migrate(asUser, m, "X")
	if err != nil || got.State != run.Completed {
		t.Fatalf("migrate = %v, state %s; want completed", err, got.State)
	}
	r.moved(m, "X")
	if exists(m.folder) {
		t.Error("the old folder is still there")
	}
}

// A running session is stopped before the move, after its snapshot, with
// the terminals on it switched away; once moved, it is rebuilt, and
// those terminals, and the ones the command switched away, come back.
func TestMigrateStopsAndRebuildsItsSession(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	m := r.oldTask("X", "mobile")
	r.openSession(m)
	r.f.clients = []string{"/dev/ttys002"}

	got, err := r.migrate(asUser, m, "X", "/dev/ttys001")
	if err != nil || got.State != run.Completed {
		t.Fatalf("migrate = %v, state %s; want completed", err, got.State)
	}
	r.moved(m, "X")
	want := []string{"snapshot as user", "away /dev/ttys002 as user", "links as user", "settings in X as user", "resume as user",
		"back /dev/ttys001 to X as user", "back /dev/ttys002 to X as user"}
	if !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called\n%q\nwant\n%q", r.f.called(), want)
	}
	if session.Tagged(m.id.Qid()) == "" {
		t.Error("X's session isn't running")
	}
}

// git failing to follow the move undoes the run before the records move:
// the folder goes back, git is told, and the session starts again where
// it was, with its terminals.
func TestAFailedRepairMovesTheFolderBack(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	m := r.oldTask("X", "mobile", "tools")
	r.openSession(m)
	r.f.clients = []string{"/dev/ttys002"}
	r.fail = func(_, name string) error {
		if name == "repair" {
			return errors.New("failpoint: migrate/repair failed")
		}
		return nil
	}

	got, err := r.migrate(asUser, m, "X")
	if err == nil || !strings.Contains(err.Error(), "failpoint") || got.State != run.Failed {
		t.Fatalf("migrate = %v, state %s; want the failpoint's error, failed", err, got.State)
	}
	r.kept(m)
	if exists(filepath.Join(r.tasks, "X")) {
		t.Error("the new folder is still there")
	}
	if a := r.activity(got, "move"); a.State != activity.Undone {
		t.Errorf("move is %s, want undone", a.State)
	}
	if session.Tagged(m.id.Qid()) == "" {
		t.Error("X's session isn't running again")
	}
	want := []string{"snapshot as user", "away /dev/ttys002 as user", "resume as user", "back /dev/ttys002 to X as user"}
	if !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called\n%q\nwant\n%q", r.f.called(), want)
	}
}

// A run cut short during move, found with both the old folder and the new
// one there, can't tell which is the task's: it parks, and moves nothing.
func TestAMoveFoundHalfDoneIsUnknown(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile")
	started := r.start(asUser, m, "X")
	r.cutShort(started)
	to := filepath.Join(r.tasks, "X")
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to, "notes"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := r.execute(started)
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, to) {
		t.Fatalf("migrate = %v, state %s, reason %q; want parked, naming %s", err, got.State, got.Reason, to)
	}
	r.kept(m)
	if !exists(filepath.Join(to, "notes")) {
		t.Error("the new folder's file went")
	}
}

// A run cut short after the folder moved, before its checkpoint, finds
// the folder at its new place, git's record of it still at the old: move
// happened, and isn't run again; the run goes on, and repair tells git.
func TestMovedHereIsHappened(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile", "tools")
	started := r.start(asUser, m, "X")
	r.cutShort(started)
	if err := os.MkdirAll(r.tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(m.folder, filepath.Join(r.tasks, "X")); err != nil {
		t.Fatal(err)
	}

	got, err := r.execute(started)
	if err != nil || got.State != run.Completed {
		t.Fatalf("migrate = %v, state %s; want completed", err, got.State)
	}
	if a := r.activity(got, "move"); a.State != activity.Done || a.Output != nil || a.Attempts != 1 {
		t.Errorf("move = %s, output %s, %d attempts; want done by its probe, not run again", a.State, a.Output, a.Attempts)
	}
	r.moved(m, "X")
}

// Past the pivot nothing is undone: a failure parks the run, with the
// task moved, for a resume to finish.
func TestAFailureAfterRecordsParks(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile")
	r.fail = func(_, name string) error {
		if name == "settings" {
			return errors.New("failpoint: migrate/settings failed")
		}
		return nil
	}

	got, err := r.migrate(asUser, m, "X")
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, "failpoint") {
		t.Fatalf("migrate = %v, state %s, reason %q; want parked with the failpoint's error", err, got.State, got.Reason)
	}
	r.moved(m, "X")
	if a := r.activity(got, "rebuild"); a.State != activity.Pending {
		t.Errorf("rebuild is %s, want pending", a.State)
	}
}

// A session of the task's name that isn't tagged with its id may not be
// wisp's: the run won't stop it, nor move the folder under it. It is a
// conflict, and nothing changes.
func TestAnUntaggedSessionOfTheTasksNameIsAConflict(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	m := r.oldTask("X", "mobile")
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "agent", Dir: m.folder, Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}

	got, err := r.migrate(asUser, m, "X")
	if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "isn't tagged") || got.State != run.Failed {
		t.Fatalf("migrate = %v, state %s; want a conflict about the untagged session, failed", err, got.State)
	}
	r.kept(m)
	if !tmux.SessionExists("X") || len(r.f.called()) != 0 {
		t.Errorf("session running %v, steps called %q; want it running, none called", tmux.SessionExists("X"), r.f.called())
	}
}

// task/migrate refuses every agent: an agent's run is refused at stop,
// before anything changes, and each activity's Do and Undo refuse an
// agent, and a context with no caller, on their own.
func TestEveryMigrateActivityRefusesAnAgent(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile")
	agent := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(m.id)}
	const refused = "agents can't migrate tasks: it moves every task's folders; ask the user"

	got, err := r.migrate(agent, m, "Y")
	if errs.CodeOf(err) != errs.RefusedForAgent || err.Error() != refused || got.State != run.Failed {
		t.Fatalf("migrate = %v, state %s; want %q, failed", err, got.State, refused)
	}
	if a := got.Activities[0]; a.Name != "stop" || a.State != activity.Failed {
		t.Errorf("%s is %s, want stop failed", a.Name, a.State)
	}
	for _, a := range got.Activities[1:] {
		if a.State != activity.Pending {
			t.Errorf("%s is %s, want pending", a.Name, a.State)
		}
	}

	in, err := json.Marshal(Input{TaskID: m.id, Name: "Y"})
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := json.Marshal(stopOutput{Stopped: true})
	if err != nil {
		t.Fatal(err)
	}
	outputs := map[string]json.RawMessage{"stop": stopped, "move": json.RawMessage(`{"moved":true}`)}
	asAgent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(m.id),
		Scope: actor.Scope{Tasks: []string{string(m.id)}}})
	for name, d := range Workflow(r.config(), r.f.steps()).Activities {
		for who, ctx := range map[string]context.Context{"an agent": asAgent, "no caller": context.Background()} {
			want := func(err error) bool { return errs.CodeOf(err) == errs.RefusedForAgent }
			if who == "no caller" {
				want = func(err error) bool { return errors.Is(err, check.ErrNoCaller) }
			}
			tx, err := r.st.DB.Begin()
			if err != nil {
				t.Fatal(err)
			}
			c := activity.Call{Input: in, Outputs: outputs, Tx: tx, Out: &r.out, Stdout: io.Discard}
			if _, err := d.Do(ctx, c); !want(err) {
				t.Errorf("%s's Do as %s = %v, want it refused", name, who, err)
			}
			if d.Undo != nil {
				if err := d.Undo(ctx, c); !want(err) {
					t.Errorf("%s's Undo as %s = %v, want it refused", name, who, err)
				}
			}
			_ = tx.Rollback()
		}
	}
	r.kept(m)
	if len(r.f.called()) != 0 || exists(filepath.Join(r.tasks, "Y")) {
		t.Errorf("steps called %q, new folder made %v; want neither", r.f.called(), exists(filepath.Join(r.tasks, "Y")))
	}
}

// A terminal closed since wisp switched it away can't be switched back:
// that is a warning, as it is today, never the run's error. After the
// pivot the run completes; before it, it is undone, with the other
// terminals back on the session.
func TestATerminalThatCantSwitchIsAWarning(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  string // the step a failpoint fails
		state run.State
		want  []string
	}{
		{name: "completed", state: run.Completed, want: []string{"snapshot as user", "away /dev/ttys003 as user",
			"links as user", "settings in X as user", "resume as user", "back /dev/ttys001 to X as user", "back /dev/ttys003 to X as user"}},
		{name: "undone", fail: "repair", state: run.Failed, want: []string{"snapshot as user", "away /dev/ttys003 as user",
			"resume as user", "back /dev/ttys001 to X as user", "back /dev/ttys003 to X as user"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			tmuxServer(t, r)
			m := r.oldTask("X", "mobile")
			r.openSession(m)
			r.f.clients = []string{"/dev/ttys002", "/dev/ttys003"}
			r.f.broken = "/dev/ttys002"
			r.fail = func(_, name string) error {
				if name == tc.fail {
					return errors.New("failpoint: migrate/" + name + " failed")
				}
				return nil
			}

			got, err := r.migrate(asUser, m, "X", "/dev/ttys001")
			if got.State != tc.state || tc.fail == "" && err != nil || tc.fail != "" && !strings.Contains(fmt.Sprint(err), "failpoint") {
				t.Fatalf("migrate = %v, state %s; want state %s, and the failpoint's error if any", err, got.State, tc.state)
			}
			if !reflect.DeepEqual(r.f.called(), tc.want) {
				t.Errorf("steps called\n%q\nwant\n%q", r.f.called(), tc.want)
			}
			for _, line := range []string{"couldn't switch /dev/ttys002 away from X: can't find client", "couldn't switch /dev/ttys002 to X: can't find client"} {
				if !strings.Contains(r.out.String(), line) {
					t.Errorf("output %q doesn't warn %q", r.out.String(), line)
				}
			}
			if session.Tagged(m.id.Qid()) == "" {
				t.Error("X's session isn't running")
			}
		})
	}
}

// A stop its probe found done has no output: it was cut short. It is
// taken to have stopped the session only when the session ran when the
// run started (Input.SessionRan), so a run whose session wasn't running
// never starts one.
func TestAStopFoundDoneRebuildsOnlyASessionThatRan(t *testing.T) {
	for _, ran := range []bool{false, true} {
		t.Run(fmt.Sprint("ran=", ran), func(t *testing.T) {
			r := newRig(t)
			m := r.oldTask("X", "mobile")
			started := r.startIn(asUser, m, Input{TaskID: m.id, Name: "X", SessionRan: ran})
			if _, err := r.st.DB.Exec("UPDATE workflow_activity SET state = 'started', attempts = 1 WHERE run_id = ? AND name = 'stop'",
				string(started.ID)); err != nil {
				t.Fatal(err)
			}

			got, err := r.execute(started)
			if err != nil || got.State != run.Completed {
				t.Fatalf("migrate = %v, state %s; want completed", err, got.State)
			}
			if a := r.activity(got, "stop"); a.Output != nil {
				t.Fatalf("stop's output = %s, want none: its probe found it done", a.Output)
			}
			if resumed := slices.Contains(r.f.called(), "resume as user"); resumed != ran {
				t.Errorf("steps called %q: resumed %v, want %v", r.f.called(), resumed, ran)
			}
		})
	}
}

// move's and repair's probes can't look in a folder: that is Unknown,
// never "not there". Here the task's mobile worktree is in a folder they
// can't look in, at its new place; its tools worktree moved, and git
// follows it, so ignoring mobile would say Happened.
func TestAWorktreeTheProbesCantLookAtIsUnknown(t *testing.T) {
	r := newRig(t)
	folder := filepath.Join(r.old, "X")
	tools := filepath.Join(folder, "tools")
	gittest.Run(t, r.repos["tools"], "worktree", "add", "-q", "-b", "X", tools, "main")
	m := r.record("X", folder, map[string]string{"mobile": filepath.Join(folder, "locked", "mobile"), "tools": tools})
	to := filepath.Join(r.tasks, "X")
	if err := os.MkdirAll(r.tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folder, to); err != nil {
		t.Fatal(err)
	}
	if err := worktree.Repair(actor.With(context.Background(), asUser), check.Migrate, m.id.Qid(), tools, filepath.Join(to, "tools")); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(to, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	in, err := json.Marshal(Input{TaskID: m.id, Name: "X"})
	if err != nil {
		t.Fatal(err)
	}
	acts := Workflow(r.config(), r.f.steps()).Activities
	for _, name := range []string{"move", "repair"} {
		got, err := acts[name].Probe(context.Background(), activity.Call{Input: in})
		if got != probe.Unknown || err == nil || !strings.Contains(err.Error(), "locked") {
			t.Errorf("%s's probe = %s, %v; want Unknown, naming the folder it can't look in", name, got, err)
		}
	}
}

// ProgressOf reads what a migrate run has done, as wisp migrate plans
// from it: its name, whether its records moved, and whether stop stopped
// the session. A stop a probe found done stopped it only when the session
// ran when the run started.
func TestProgressOf(t *testing.T) {
	in := func(sessionRan bool) json.RawMessage {
		b, _ := json.Marshal(Input{TaskID: "qid::task:x", Name: "feat", SessionRan: sessionRan})
		return b
	}
	acts := func(done int, stop string) []activity.Row {
		var rows []activity.Row
		for i, name := range []string{"stop", "move", "repair", "links", "records", "settings", "rebuild"} {
			r := activity.Row{Seq: i + 1, Name: name, State: activity.Pending}
			if i < done {
				r.State = activity.Done
			}
			rows = append(rows, r)
		}
		if stop != "" {
			rows[0].Output = json.RawMessage(stop)
		}
		return rows
	}
	for name, c := range map[string]struct {
		r    run.Run
		want Progress
	}{
		"nothing done":           {run.Run{Input: in(true), Activities: acts(0, "")}, Progress{Name: "feat"}},
		"stopped":                {run.Run{Input: in(false), Activities: acts(1, `{"stopped":true}`)}, Progress{Name: "feat", Stopped: true}},
		"stopped nothing":        {run.Run{Input: in(true), Activities: acts(1, `{"stopped":false}`)}, Progress{Name: "feat"}},
		"probed, session ran":    {run.Run{Input: in(true), Activities: acts(1, "")}, Progress{Name: "feat", Stopped: true}},
		"probed, session didn't": {run.Run{Input: in(false), Activities: acts(1, "")}, Progress{Name: "feat"}},
		"records moved":          {run.Run{Input: in(false), Activities: acts(5, `{"stopped":true}`)}, Progress{Name: "feat", Moved: true, Stopped: true}},
	} {
		got, err := ProgressOf(c.r)
		if err != nil || got != c.want {
			t.Errorf("%s: ProgressOf = %+v, %v; want %+v", name, got, err, c.want)
		}
	}
	if _, err := ProgressOf(run.Run{Input: json.RawMessage("nope")}); err == nil {
		t.Error("ProgressOf of a run whose input isn't JSON gave no error")
	}
}

// An undo that finds the folder back already, moved by hand or by an
// undo cut short before it told git, still tells git where each worktree
// is: git may still have them at the new place.
func TestAnUndoFindingTheFolderBackTellsGit(t *testing.T) {
	r := newRig(t)
	m := r.oldTask("X", "mobile", "tools")
	r.fail = func(_, name string) error {
		if name != "repair" {
			return nil
		}
		// git has the worktrees in the tasks folder by now; the folder
		// goes back by hand.
		if err := os.Rename(filepath.Join(r.tasks, "X"), m.folder); err != nil {
			return err
		}
		return errors.New("failpoint: migrate/repair failed")
	}

	got, err := r.migrate(asUser, m, "X")
	if err == nil || got.State != run.Failed {
		t.Fatalf("migrate = %v, state %s; want failed", err, got.State)
	}
	r.kept(m)
}

// A move to another disk is a conflict saying tasks_dir has to be on the
// old folder's disk; any other error is as it was.
func TestOtherDiskSaysWhereTasksDirGoes(t *testing.T) {
	err := otherDisk(&task.OtherDiskError{From: "/a/feat", Dir: "/b"})
	if want := "/a/feat and /b are on different disks, and wisp moves a folder only by renaming it: put tasks_dir on the old one's disk"; err == nil || err.Error() != want || errs.CodeOf(err) != errs.Conflict {
		t.Errorf("otherDisk = %v, want the conflict %q", err, want)
	}
	other := errors.New("other")
	if got := otherDisk(other); got != other {
		t.Errorf("otherDisk of another error = %v, want it as it was", got)
	}
}
