package rename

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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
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

// fakes stand in for the rename's steps: each records its call with
// the caller from its context, refusing with no caller as the real ones
// do, and fails with linksErr or hooksErr when set.
type fakes struct {
	mu                 sync.Mutex
	calls              []string
	linksErr, hooksErr error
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

func (f *fakes) steps() steps {
	return steps{
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to string, _ io.Writer) error {
			if err := f.call(ctx, "links %s to %s", filepath.Base(from), filepath.Base(to)); err != nil {
				return err
			}
			return f.linksErr
		},
		RunRenameHooks: func(ctx context.Context, taskID task.ID, oldName string, _ io.Writer) error {
			if err := f.call(ctx, "hooks from %s", oldName); err != nil {
				return err
			}
			return f.hooksErr
		},
	}
}

// rig is a temp store, two clones with a remote (mobile and tools, on
// main), a tasks folder, and the fake steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	root  string
	tasks string
	repos map[string]string // name: the main checkout
	f     *fakes
	fail  func(workflow, activity string) error
	out   bytes.Buffer // the engine's lines
	// stdout is what the command prints as its result: in wispd, the run's
	// watchers' stdout.
	stdout bytes.Buffer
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
	r := &rig{t: t, st: st, root: root, tasks: filepath.Join(root, "tasks"), repos: map[string]string{}, f: &fakes{}}
	for _, name := range []string{"mobile", "tools"} {
		_, clone, _ := gittest.RemoteRepos(t)
		r.repos[name] = clone
	}
	return r
}

// made is a task the rig made: its worktrees on a branch of their name,
// each in its folder.
type made struct {
	id     task.ID
	name   string // the task's name: repo/name for a lone worktree
	wname  string // its worktrees' name
	folder string // the task's folder: the worktree itself for a lone one
	lone   bool
	paths  map[string]string      // repo: the worktree's path
	ids    map[string]worktree.ID // repo: the worktree's id
}

// makeTask makes a task of the tasks folder, with a worktree of each
// repo in it.
func (r *rig) makeTask(name string, repos ...string) made {
	r.t.Helper()
	folder := filepath.Join(r.tasks, name)
	ps := map[string]string{}
	for _, repo := range repos {
		ps[repo] = filepath.Join(folder, repo)
	}
	return r.record(made{name: name, wname: name, folder: folder, paths: ps})
}

// lone makes a lone worktree of repo at <root>/<repo>/<name>: its own
// task, named <repo>/<name>, whose folder is the worktree.
func (r *rig) lone(repo, name string) made {
	r.t.Helper()
	path := filepath.Join(r.root, repo, name)
	return r.record(made{name: repo + "/" + name, wname: name, folder: path, lone: true, paths: map[string]string{repo: path}})
}

func (r *rig) record(m made) made {
	r.t.Helper()
	for repo, p := range m.paths {
		gittest.Run(r.t, r.repos[repo], "worktree", "add", "-q", "-b", m.wname, p, "main")
	}
	now := time.Now().UTC()
	m.ids = map[string]worktree.ID{}
	r.inTx(func(tx sqlite.Tx) error {
		id, err := task.Create(tx, m.name, m.folder, now)
		if err != nil {
			return err
		}
		m.id = id
		for repo, p := range m.paths {
			w := worktree.Worktree{Repo: "github.com/acme/" + repo, RepoName: repo, Name: m.wname, Path: p, CreatedAt: now}
			if err := worktree.Insert(tx, &w); err != nil {
				return err
			}
			m.ids[repo] = w.ID
			if err := members.Add(tx, id, w.ID); err != nil {
				return err
			}
		}
		_, err = session.Create(tx, id.Qid(), m.name)
		return err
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

// input is a rename of m to to, as wisp rename plans it: its folder goes
// beside where it is, under the new name, and each worktree with it;
// with branch, each worktree's branch is renamed too.
func (r *rig) input(m made, to string, branch bool) Input {
	in := Input{TaskID: m.id, OldName: m.wname, NewName: to, NewSession: to, OldFolder: m.folder,
		NewFolder: filepath.Join(filepath.Dir(m.folder), to)}
	if m.lone {
		in.NewSession = strings.TrimSuffix(m.name, m.wname) + to
	}
	for repo, p := range m.paths {
		in.Moves = append(in.Moves, Move{Worktree: m.ids[repo], Repo: repo, RepoDir: r.repos[repo], From: p,
			To: paths.Moved(p, in.OldFolder, in.NewFolder), RenameBranch: branch})
	}
	sort.Slice(in.Moves, func(i, j int) bool { return in.Moves[i].Repo < in.Moves[j].Repo })
	return in
}

// engine runs rename with the fakes.
func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(workflow(r.f.steps())), run.Options{
		Self:    self,
		Alive:   func(o run.Owner) (bool, error) { return o == self, nil },
		Scope:   scope,
		Backoff: []time.Duration{},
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

// start starts a rename with the input in, as by.
func (r *rig) start(by actor.Actor, m made, in Input) run.Run {
	r.t.Helper()
	got, err := r.engine().Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(in), LockKey: string(m.id), TaskID: m.id.Qid(), Task: m.name, Input: in,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// rename starts a rename with the input in, as by, and executes it.
func (r *rig) rename(by actor.Actor, m made, in Input) (run.Run, error) {
	r.t.Helper()
	return r.execute(r.start(by, m, in))
}

func (r *rig) execute(got run.Run) (run.Run, error) {
	return r.engine().Execute(context.Background(), got.ID, nil)
}

// renamed fails the test unless m's folder is at in.NewFolder, git has
// each worktree there, and the records say so under the new names.
func (r *rig) renamed(m made, in Input) {
	r.t.Helper()
	if exists(in.OldFolder) || !exists(in.NewFolder) {
		r.t.Errorf("after the rename: %s there %v, %s there %v; want only the new", in.OldFolder, exists(in.OldFolder), in.NewFolder, exists(in.NewFolder))
	}
	t, err := task.GetTask(r.st, m.id)
	if err != nil || t.Name != in.NewSession || t.Folder != in.NewFolder {
		r.t.Errorf("task after the rename = %+v (%v), want %s in %s", t, err, in.NewSession, in.NewFolder)
	}
	ws, err := task.Members(r.st, m.id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, w := range ws {
		want := paths.Moved(m.paths[w.RepoName], in.OldFolder, in.NewFolder)
		if w.Path != want || w.Name != in.NewName {
			r.t.Errorf("%s's record is %s at %s, want %s at %s", w.RepoName, w.Name, w.Path, in.NewName, want)
		}
		if got := worktree.LinkedAt(want); got != probe.Happened {
			r.t.Errorf("%s: git has it there: %s, want %s", want, got, probe.Happened)
		}
	}
	if s, err := session.Get(r.st, m.id.Qid()); err != nil || s.Name != in.NewSession {
		r.t.Errorf("session after the rename = %+v (%v), want it named %s", s, err, in.NewSession)
	}
}

// kept fails the test unless m's folder, git's record of its worktrees,
// its branches and its records are as they were, and no task_renamed
// event was written.
func (r *rig) kept(m made, in Input) {
	r.t.Helper()
	if !exists(in.OldFolder) || exists(in.NewFolder) {
		r.t.Errorf("%s there %v, %s there %v; want only the old", in.OldFolder, exists(in.OldFolder), in.NewFolder, exists(in.NewFolder))
	}
	t, err := task.GetTask(r.st, m.id)
	if err != nil || t.Name != m.name || t.Folder != m.folder {
		r.t.Errorf("task = %+v (%v), want %s in %s as it was", t, err, m.name, m.folder)
	}
	for repo, p := range m.paths {
		if got := worktree.LinkedAt(p); got != probe.Happened {
			r.t.Errorf("%s's worktree: git has it at %s: %s, want %s", repo, p, got, probe.Happened)
		}
		if got := worktree.Branch(p); got != m.wname {
			r.t.Errorf("%s's branch is %s, want %s", repo, got, m.wname)
		}
	}
	ws, err := task.Members(r.st, m.id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, w := range ws {
		if w.Path != m.paths[w.RepoName] || w.Name != m.wname {
			r.t.Errorf("%s's record is %s at %s, want %s at %s", w.RepoName, w.Name, w.Path, m.wname, m.paths[w.RepoName])
		}
	}
	if s, err := session.Get(r.st, m.id.Qid()); err != nil || s.Name != m.name {
		r.t.Errorf("session = %+v (%v), want it named %s as it was", s, err, m.name)
	}
	if es, err := log.Find(r.st.DB, log.TaskRenamed, "", "", m.id.Qid()); err != nil || len(es) != 0 {
		r.t.Errorf("task_renamed events = %+v (%v), want none", es, err)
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
// ends.
func tmuxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-rename-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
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

// The plan: move the folder, tell git, rename the records (the pivot),
// then each branch --branch renames, link Claude's folders and run the
// hooks. Each step after the records is best effort.
func TestPlan(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile", "tools")
	p := Plan(r.input(m, "Y", true))
	var names []string
	for _, s := range p.Steps {
		names = append(names, s.Name)
	}
	if want := []string{"move", "repair", "records", "branch:mobile", "branch:tools", "links", "hooks"}; !reflect.DeepEqual(names, want) {
		t.Errorf("steps %q, want %q", names, want)
	}
	if p.Pivot != "records" {
		t.Errorf("pivot %q, want records", p.Pivot)
	}
	if got := Plan(r.input(m, "Y", false)).Steps; len(got) != 5 || slices.ContainsFunc(got, func(s run.Step) bool { return strings.HasPrefix(s.Name, "branch") }) {
		t.Errorf("without --branch, steps %+v; want no branch step", got)
	}
	acts := workflow(steps{}).Activities
	for name, want := range map[string]activity.Kind{
		"move": activity.Checked, "repair": activity.Checked, "records": activity.Local,
		"branch": activity.Unchecked, "links": activity.Unchecked, "hooks": activity.Unchecked,
	} {
		d, ok := acts[name]
		if !ok || d.Kind != want {
			t.Errorf("%s is %s (registered %v), want %s", name, d.Kind, ok, want)
		}
		if d.Kind == activity.Checked && d.Probe == nil {
			t.Errorf("%s is checked with no probe", name)
		}
		if after := name == "branch" || name == "links" || name == "hooks"; d.BestEffort != after {
			t.Errorf("%s best effort %v, want %v", name, d.BestEffort, after)
		}
	}
	if len(acts) != 6 {
		t.Errorf("%d activities, want six", len(acts))
	}
}

// A rename moves the task's folder, tells git, renames its records and
// its branches, says so, links Claude's folders and runs the hooks; the
// task_renamed event names the run.
func TestRenameMovesTheTask(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile", "tools")
	in := r.input(m, "Y", true)

	got, err := r.rename(asUser, m, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("rename = %v, state %s; want completed", err, got.State)
	}
	r.renamed(m, in)
	for _, mv := range in.Moves {
		if b := worktree.Branch(mv.To); b != "Y" {
			t.Errorf("%s's branch is %s, want Y", mv.Repo, b)
		}
	}
	if want := []string{"links X to Y as user", "hooks from X as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	if want := "wisp: renamed X to Y\nwisp: renamed mobile's branch to Y\nwisp: renamed tools's branch to Y\n"; r.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", r.stdout.String(), want)
	}
	es, err := log.Find(r.st.DB, log.TaskRenamed, "", "", m.id.Qid())
	if err != nil || len(es) != 1 {
		t.Fatalf("events = %+v, %v; want one task_renamed", es, err)
	}
	if e, want := es[0], map[string]any{"from": "X", "to": "Y"}; e.Task != "Y" || e.RunID != got.ID.Qid() || e.Actor.Kind != actor.User || !reflect.DeepEqual(e.Detail, want) {
		t.Errorf("event = %+v, want task_renamed of Y by the user's run, with %v", e, want)
	}
}

// A lone worktree is its own task, named <repo>/<name>: its folder, the
// worktree, goes beside it, and the task and its session take
// <repo>/<new>.
func TestRenameMovesALoneWorktree(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")
	in := r.input(m, "feat2", false)
	if in.NewSession != "mobile/feat2" {
		t.Fatalf("the input's new session is %s", in.NewSession)
	}

	got, err := r.rename(asUser, m, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("rename = %v, state %s; want completed", err, got.State)
	}
	r.renamed(m, in)
	if b := worktree.Branch(in.NewFolder); b != "feat" {
		t.Errorf("the branch is %s, want feat kept without --branch", b)
	}
	es, err := log.Find(r.st.DB, log.TaskRenamed, "", "", m.id.Qid())
	if want := map[string]any{"from": "mobile/feat", "to": "mobile/feat2"}; err != nil || len(es) != 1 || !reflect.DeepEqual(es[0].Detail, want) {
		t.Errorf("events = %+v (%v), want one with %v", es, err, want)
	}
}

// git failing to follow the move, or the records failing, undoes the run
// before the pivot: the folder goes back and git is told, and nothing
// else changes.
func TestAFailedRepairMovesTheFolderBack(t *testing.T) {
	for _, step := range []string{"repair", "records"} {
		t.Run(step, func(t *testing.T) {
			r := newRig(t)
			m := r.makeTask("X", "mobile", "tools")
			in := r.input(m, "Y", true)
			r.fail = func(_, name string) error {
				if name == step {
					return errors.New("failpoint: rename/" + step + " failed")
				}
				return nil
			}

			got, err := r.rename(asUser, m, in)
			if err == nil || !strings.Contains(err.Error(), "failpoint") || got.State != run.Failed {
				t.Fatalf("rename = %v, state %s; want the failpoint's error, failed", err, got.State)
			}
			r.kept(m, in)
			if a := r.activity(got, "move"); a.State != activity.Undone {
				t.Errorf("move is %s, want undone", a.State)
			}
			if len(r.f.called()) != 0 {
				t.Errorf("steps called %q, want none", r.f.called())
			}
		})
	}
}

// The steps after the pivot are best effort: links or hooks that fail
// are a warning, and the run completes, renamed.
func TestAFailedLinkOrHookIsAWarning(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", false)
	r.f.linksErr = errors.New("no links")
	r.f.hooksErr = errors.New("a hook failed")

	got, err := r.rename(asUser, m, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("rename = %v, state %s; want completed", err, got.State)
	}
	r.renamed(m, in)
	for _, want := range []string{"links failed: no links", "hooks failed: a hook failed"} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("the run's lines\n%s\nhave no warning %q", r.out.String(), want)
		}
	}
}

// A branch rename that fails, as when the branch is gone, keeps the
// branch and says so; the run completes.
func TestABranchThatCantBeRenamedIsKept(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", true)
	gittest.Run(t, m.paths["mobile"], "checkout", "-q", "-b", "other")
	gittest.Run(t, m.paths["mobile"], "branch", "-q", "-D", "X")

	got, err := r.rename(asUser, m, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("rename = %v, state %s; want completed", err, got.State)
	}
	if a := r.activity(got, "branch:mobile"); a.State != activity.Done {
		t.Errorf("branch:mobile is %s, want done", a.State)
	}
	if b := worktree.Branch(in.Moves[0].To); b != "other" {
		t.Errorf("the branch is %s, want other, as it was", b)
	}
	// The line is the one wisp rename always printed, among the run's.
	if want := "wisp: kept mobile's branch X: "; !strings.Contains(r.out.String(), want) {
		t.Errorf("the run's lines\n%s\nhave no %q", r.out.String(), want)
	}
}

// A rename cut short during move, found with both the old folder and the
// new one there, can't tell which is the task's: it parks, and moves
// nothing.
func TestAMoveFoundHalfDoneIsUnknown(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", false)
	started := r.start(asUser, m, in)
	r.cutShort(started)
	if err := os.MkdirAll(in.NewFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in.NewFolder, "notes"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := r.execute(started)
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, in.NewFolder) {
		t.Fatalf("rename = %v, state %s, reason %q; want parked, naming %s", err, got.State, got.Reason, in.NewFolder)
	}
	if !exists(filepath.Join(in.NewFolder, "notes")) || !exists(in.OldFolder) {
		t.Error("a folder was moved or changed")
	}
}

// A rename cut short after the folder moved, before its checkpoint,
// finds the folder at its new place with git's record of it still at the
// old: move happened, and isn't run again; the run goes on, and repair
// tells git.
func TestMovedHereIsHappened(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile", "tools")
	in := r.input(m, "Y", false)
	started := r.start(asUser, m, in)
	r.cutShort(started)
	if err := os.Rename(in.OldFolder, in.NewFolder); err != nil {
		t.Fatal(err)
	}

	got, err := r.execute(started)
	if err != nil || got.State != run.Completed {
		t.Fatalf("rename = %v, state %s; want completed", err, got.State)
	}
	if a := r.activity(got, "move"); a.State != activity.Done || a.Output != nil || a.Attempts != 1 {
		t.Errorf("move = %s, output %s, %d attempts; want done by its probe, not run again", a.State, a.Output, a.Attempts)
	}
	r.renamed(m, in)
}

// cutShort leaves got as a process stopped during move leaves it: move
// started.
func (r *rig) cutShort(got run.Run) {
	r.t.Helper()
	if _, err := r.st.DB.Exec("UPDATE workflow_activity SET state = 'started', attempts = 1 WHERE run_id = ? AND name = 'move'", string(got.ID)); err != nil {
		r.t.Fatal(err)
	}
}

// A session of the task that runs again, started by hand since wisp
// rename checked, holds the old paths: move is a conflict, and nothing
// changes.
func TestARunningSessionIsAConflict(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", false)
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "agent", Dir: m.folder, Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}

	got, err := r.rename(asUser, m, in)
	want := "X is running, and its agents and servers hold the old paths. Stop it first with wisp archive X; wisp resume Y brings it back after the rename"
	if errs.CodeOf(err) != errs.Conflict || err.Error() != want || got.State != run.Failed {
		t.Fatalf("rename = %v, state %s; want the conflict %q, failed", err, got.State, want)
	}
	r.kept(m, in)
}

// The scope table through the run: an agent may rename a sub task of its
// own, but not its own task, which is refused at the first step, before
// anything changes.
func TestAnAgentRenamesASubTaskButNotItsOwn(t *testing.T) {
	r := newRig(t)
	p := r.makeTask("P", "mobile")
	c := r.makeTask("C", "tools")
	if _, err := r.st.DB.Exec(`UPDATE task SET parent_id = ? WHERE id = ?`, string(p.id), string(c.id)); err != nil {
		t.Fatal(err)
	}
	by := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(p.id)}

	cin := r.input(c, "C2", true)
	got, err := r.rename(by, c, cin)
	if err != nil || got.State != run.Completed {
		t.Fatalf("P's agent's rename of C = %v, state %s; want completed", err, got.State)
	}
	r.renamed(c, cin)

	pin := r.input(p, "P2", true)
	got, err = r.rename(by, p, pin)
	const refused = "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"
	if errs.CodeOf(err) != errs.RefusedForAgent || err.Error() != refused || got.State != run.Failed {
		t.Fatalf("P's agent's rename of P = %v, state %s; want %q, failed", err, got.State, refused)
	}
	if a := got.Activities[0]; a.Name != "move" || a.State != activity.Failed {
		t.Errorf("%s is %s, want move failed", a.Name, a.State)
	}
	r.kept(p, pin)
	if want := []string{"links C to C2 as agent", "hooks from C as agent"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q: C's alone", r.f.called(), want)
	}
}

// Every activity's Do and Undo refuse with no caller, and an agent
// outside its sub tasks, before they change anything.
func TestEveryRenameActivityRefusesWithoutACaller(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", true)
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	outputs := map[string]json.RawMessage{"move": json.RawMessage(`{"moved":true}`)}
	asAgent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(m.id),
		Scope: actor.Scope{Tasks: []string{string(m.id)}}})
	args := map[string]json.RawMessage{"branch": json.RawMessage(`{"repo":"mobile"}`)}
	for name, d := range workflow(r.f.steps()).Activities {
		for who, ctx := range map[string]context.Context{"an agent": asAgent, "no caller": context.Background()} {
			want := func(err error) bool { return errs.CodeOf(err) == errs.RefusedForAgent }
			if who == "no caller" {
				want = func(err error) bool { return errors.Is(err, check.ErrNoCaller) }
			}
			tx, err := r.st.DB.Begin()
			if err != nil {
				t.Fatal(err)
			}
			c := activity.Call{Args: args[name], Input: raw, Outputs: outputs, Tx: tx, Out: &r.out, Stdout: io.Discard}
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
	r.kept(m, in)
	if len(r.f.called()) != 0 {
		t.Errorf("steps called %q, want none", r.f.called())
	}
}

// An undo that finds the folder back already, moved by hand or by an
// undo cut short before it told git, still tells git where each worktree
// is: git may still have them at the new place.
func TestAnUndoFindingTheFolderBackTellsGit(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile", "tools")
	in := r.input(m, "Y", false)
	r.fail = func(_, name string) error {
		if name != "repair" {
			return nil
		}
		// git has the worktrees at Y by now; the folder goes back by hand.
		if err := os.Rename(in.NewFolder, in.OldFolder); err != nil {
			return err
		}
		return errors.New("failpoint: rename/repair failed")
	}

	got, err := r.rename(asUser, m, in)
	if err == nil || got.State != run.Failed {
		t.Fatalf("rename = %v, state %s; want failed", err, got.State)
	}
	r.kept(m, in)
}

// A run cut short during move, found with only the new folder there,
// when none of the task's folders is a git worktree, has nothing to tell
// the task's folder by: it parks, saying it can't tell, not that the
// folder isn't the task's.
func TestAMoveWithNoWorktreeToCheckCantTell(t *testing.T) {
	r := newRig(t)
	m := r.makeTask("X", "mobile")
	in := r.input(m, "Y", false)
	for i := range in.Moves {
		in.Moves[i].RepoDir = "" // as for a folder that isn't a git worktree
	}
	started := r.start(asUser, m, in)
	r.cutShort(started)
	if err := os.Rename(in.OldFolder, in.NewFolder); err != nil {
		t.Fatal(err)
	}

	got, err := r.execute(started)
	var parked *run.ParkedError
	want := "wisp can't tell whether " + in.NewFolder + " is the task's folder moved from " + in.OldFolder
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, want) {
		t.Fatalf("rename = %v, state %s, reason %q; want parked, saying %q", err, got.State, got.Reason, want)
	}
}

// A move to another disk is a conflict saying the new folder has to be on
// the task's folder's disk, not migrate's advice; any other error is as it
// was.
func TestOtherDiskSaysTheNewFolderMustBeOnTheSameDisk(t *testing.T) {
	err := otherDisk(&task.OtherDiskError{From: "/a/X", Dir: "/b"})
	if want := "/a/X and /b are on different disks, and wisp moves a folder only by renaming it: the new folder has to be on the same disk as the task's folder"; err == nil || err.Error() != want || errs.CodeOf(err) != errs.Conflict {
		t.Errorf("otherDisk = %v, want the conflict %q", err, want)
	}
	other := errors.New("other")
	if got := otherDisk(other); got != other {
		t.Errorf("otherDisk of another error = %v, want it as it was", got)
	}
}
