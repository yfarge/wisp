package add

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
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/skills"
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

// fakes stand in for the add's steps that need tmux or a terminal: each
// records its call with the caller from its context, refusing with no
// caller as the real ones do. Settings writes the settings file, so its
// probe and undo are real. SetupStarted and Teardown are the real ones,
// with cfg.
type fakes struct {
	mu    sync.Mutex
	calls []string
	// during is called inside OpenSession and OpenRepoWindows: what you
	// do while wisp add opens windows.
	during func()
	// tmux makes the windows real, on the test's own server (tmuxServer):
	// OpenSession starts a session of the task's name, tagged with its id,
	// with an agent window and a repo:terminal window per repo, as wisp's
	// command does; OpenRepoWindows opens a repo:terminal window in the
	// session tagged with the task.
	tmux bool
	// st is the store InTx writes in.
	st *sqlite.Store
	// names are the sessions OpenSession opened, by task, for
	// ResumeSession to open again.
	names map[task.ID]string
	// resuming is called as ResumeSession starts: what you do meanwhile.
	resuming func()
	// unwritable makes Settings write no file, warning on out as wisp's
	// command does when it can't.
	unwritable bool
	// cfg is the config the real steps read: a repo's teardown.
	cfg Config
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

func (f *fakes) steps() steps {
	real := Deps{Store: f.st, Config: f.cfg, Exe: "/bin/wisp"}.steps()
	return steps{
		SetupStarted: real.SetupStarted,
		Teardown:     real.Teardown,
		Settings: func(ctx context.Context, taskID task.ID, folder string, out io.Writer) error {
			if err := f.call(ctx, "settings"); err != nil {
				return err
			}
			path := filepath.Join(folder, ".claude", "settings.json")
			if f.unwritable {
				fmt.Fprintf(out, "wisp: warning: writing %s: permission denied\n", path)
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
				return err
			}
			// It links the repos' skills, as wisp's command does: each
			// folder in the task's but .claude is a worktree.
			entries, err := os.ReadDir(folder)
			if err != nil {
				return err
			}
			var repos []skills.Repo
			for _, e := range entries {
				if e.IsDir() && e.Name() != ".claude" {
					repos = append(repos, skills.Repo{Name: e.Name(), Path: filepath.Join(folder, e.Name())})
				}
			}
			if res := skills.Reconcile(folder, repos); len(res.Errors) > 0 {
				return errors.New(strings.Join(res.Errors, "; "))
			}
			return nil
		},
		OpenSession: func(ctx context.Context, in Input, setupRuns map[string]runs.ID, _ io.Writer) error {
			repos := slices.Sorted(func(yield func(string) bool) {
				for r, id := range setupRuns {
					if !yield(fmt.Sprintf("%s=%t", r, id != "")) {
						return
					}
				}
			})
			if err := f.call(ctx, "open session %s, setup %v", in.Name, repos); err != nil {
				return err
			}
			if f.tmux {
				if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: in.Name, Window: "agent", Dir: in.Folder,
					Format: "#{window_id}", ID: string(in.TaskID)}); err != nil {
					return err
				}
				f.mu.Lock()
				f.names[in.TaskID] = in.Name
				f.mu.Unlock()
				for _, rp := range in.Repos {
					if _, err := tmux.NewWindow(in.Name, rp.RepoName+":terminal", rp.Path, "#{window_id}"); err != nil {
						return err
					}
				}
			}
			if f.during != nil {
				f.during()
			}
			return nil
		},
		OpenRepoWindows: func(ctx context.Context, in Input, repo string, setupRun runs.ID) error {
			if err := f.call(ctx, "open %s windows in %s", repo, in.Name); err != nil {
				return err
			}
			if f.tmux {
				if _, err := tmux.NewWindow(session.Tagged(in.TaskID.Qid()), repo+":terminal", in.Folder, "#{window_id}"); err != nil {
					return err
				}
			}
			if f.during != nil {
				f.during()
			}
			return nil
		},
		// ResumeSession unarchives the task, as wisp's command does, and
		// with tmux opens its session again, tagged, with an agent window.
		// A session running already, tagged with the task, is left as it
		// is: it resumed nothing.
		ResumeSession: func(ctx context.Context, in Input) (bool, error) {
			taskID := in.TaskID
			if err := f.call(ctx, "resume"); err != nil {
				return false, err
			}
			if f.resuming != nil {
				f.resuming()
			}
			if f.tmux && session.Tagged(taskID.Qid()) != "" {
				return false, nil
			}
			ids, err := members.WorktreesOf(f.st.DB, taskID)
			if err != nil {
				return false, err
			}
			if err := worktree.SetArchived(f.st.DB, ids, false); err != nil {
				return false, err
			}
			if f.tmux {
				f.mu.Lock()
				name := f.names[taskID]
				f.mu.Unlock()
				_, err := tmux.NewSession(tmux.NewSessionOptions{Name: name, Window: "agent", Dir: "/", Format: "#{window_id}", ID: string(taskID)})
				return true, err
			}
			return true, nil
		},
		OpenSetupWindow: func(ctx context.Context, in Input, repo string, setupRun runs.ID) error {
			return f.call(ctx, "open %s's setup window, run set %t", repo, setupRun != "")
		},
		InTx: func(ctx context.Context, taskID task.ID, fn func(tx sqlite.Tx) error) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			tx, err := f.st.DB.Begin()
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }() // a no-op once committed
			if err := fn(tx); err != nil {
				return err
			}
			return tx.Commit()
		},
	}
}

// rig is a temp store, two temp git repos (backend and frontend, on main
// with one commit), a tasks folder and the fake steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	root  string
	repos map[string]string // name: the main checkout
	f     *fakes
	fail  func(workflow, activity string) error
	sig   chan run.Signal
	out   bytes.Buffer // the engine's and the steps' lines
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{t: t, st: st, root: root, repos: map[string]string{}, f: &fakes{st: st, names: map[task.ID]string{}}, sig: make(chan run.Signal, 4)}
	for _, name := range []string{"backend", "frontend"} {
		dir := filepath.Join(root, "repos", name)
		gittest.Run(t, root, "init", "-q", "-b", "main", dir)
		gittest.Run(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
		r.repos[name] = dir
	}
	return r
}

// engine runs add with the fakes. A failed activity isn't tried again,
// and an agent's scope is worked out as wisp's command does.
func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(workflow(r.f.steps())), run.Options{
		Self:    self,
		Alive:   func(o run.Owner) (bool, error) { return o == self, nil },
		Scope:   scope,
		Backoff: []time.Duration{},
		Fail:    r.fail,
		Out:     &r.out,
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

// newTask is the input of an add that makes the task name with repos.
func (r *rig) newTask(name string, repos ...string) Input {
	now := time.Now().UTC()
	in := Input{
		TaskID: qid.NewOf[qid.Task](now), Name: name, Folder: filepath.Join(r.root, "tasks", name), BaseRef: "main",
		New: true, CreatedAt: now, Logs: filepath.Join(r.root, "state", "logs"),
	}
	r.addRepos(&in, repos...)
	return in
}

// join is the input of an add of repos to the task t, made by an earlier
// add, whose session runs.
func (r *rig) join(t Input, repos ...string) Input {
	in := t
	in.New, in.Checked, in.Running, in.About, in.Brief = false, t.TaskID, true, "", ""
	in.Existing = nil
	for _, rp := range t.Repos {
		in.Existing = append(in.Existing, rp.WorktreeID)
	}
	in.Repos = nil
	r.addRepos(&in, repos...)
	return in
}

func (r *rig) addRepos(in *Input, repos ...string) {
	for _, name := range repos {
		in.Repos = append(in.Repos, Repo{
			Repo: "github.com/acme/" + name, RepoName: name, Dir: r.repos[name],
			Path: filepath.Join(in.Folder, name), WorktreeID: worktree.NewID(time.Now()),
		})
	}
}

// add starts and executes an add of in as by.
func (r *rig) add(by actor.Actor, in Input) (run.Run, error) {
	r.t.Helper()
	e := r.engine()
	got, err := e.Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: in.Name,
		Input: in, MakesTask: in.New,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Execute(context.Background(), got.ID, r.sig)
}

// made adds in as the user, and fails the test unless the run completes.
func (r *rig) made(in Input) Input {
	r.t.Helper()
	if got, err := r.add(asUser, in); err != nil || got.State != run.Completed {
		r.t.Fatalf("add %s = %v, state %s; want completed", in.Name, err, got.State)
	}
	return in
}

func (r *rig) count(q string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// events are the kinds of the task's events, oldest first, with the run
// each names.
func (r *rig) events(id task.ID) []string {
	r.t.Helper()
	es, err := log.Find(r.st.DB, "", "", "", id.Qid())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		s := e.Kind
		if e.Repo != "" {
			s += " " + e.Repo
		}
		out = append(out, s)
	}
	return out
}

// branchAt is the commit a branch of the repo is at, "" for none.
func (r *rig) branchAt(repo, branch string) string {
	out, err := gittest.Try(r.repos[repo], "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func stepNames(p run.Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.Name)
	}
	return out
}

func TestPlan(t *testing.T) {
	r := newRig(t)
	twoRepos := r.newTask("X", "backend", "frontend")
	twoRepos.Repos[0].HasSetup = true
	x := r.newTask("X", "backend")
	running := r.join(x, "frontend")
	stopped := running
	stopped.Running = false
	agentStopped := stopped
	agentStopped.Agent = true
	agentStopped.Repos = slices.Clone(stopped.Repos)
	agentStopped.Repos[0].HasSetup = true
	told := r.newTask("X", "backend")
	told.About, told.Brief = "ship it", "# Ship it\n"

	for _, c := range []struct {
		name string
		in   Input
		want []string
	}{
		{"a new task with two repos, setup on one", twoRepos, []string{"records", "folder", "checkout:backend", "checkout:frontend",
			"events", "settings", "setup:backend", "windows", "setup_window:backend"}},
		{"joining a running task", running, []string{"records", "folder", "checkout:frontend", "events", "settings", "windows"}},
		{"you joining a stopped task", stopped, []string{"records", "folder", "checkout:frontend", "events", "settings",
			"resume", "windows"}},
		{"an agent joining a stopped task", agentStopped, []string{"records", "folder", "checkout:frontend", "events",
			"settings", "keep_stopped", "setup:frontend"}},
		{"with an outcome line and a brief", told, []string{"records", "folder", "checkout:backend", "events", "brief", "about",
			"settings", "windows"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := Plan(c.in)
			if got := stepNames(p); !reflect.DeepEqual(got, c.want) {
				t.Errorf("steps %q\nwant  %q", got, c.want)
			}
			if p.Pivot != "" {
				t.Errorf("pivot %q, want none", p.Pivot)
			}
		})
	}
}

func TestAddCompletes(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend", "frontend")
	in.Repos[0].HasSetup = true

	got, err := r.add(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("add = %v, state %s; want completed", err, got.State)
	}
	x, err := task.FindTask(r.st, "X")
	if err != nil || x == nil || x.ID != in.TaskID || x.Folder != in.Folder {
		t.Fatalf("task X = %+v, %v; want the planned id %s in %s", x, err, in.TaskID, in.Folder)
	}
	ms, err := task.Members(r.st, in.TaskID)
	if err != nil || len(ms) != 2 {
		t.Fatalf("X's members = %+v, %v; want backend and frontend", ms, err)
	}
	if s, err := session.Get(r.st, in.TaskID.Qid()); err != nil || s.Name != "X" {
		t.Errorf("X's session = %+v, %v; want one named X", s, err)
	}
	for _, rp := range in.Repos {
		if worktree.CheckedOut(rp.Path, "X") != probe.Happened {
			t.Errorf("no worktree of %s on X at %s", rp.RepoName, rp.Path)
		}
	}
	if want := []string{"task_created", "worktree_added backend", "worktree_added frontend"}; !reflect.DeepEqual(r.events(in.TaskID), want) {
		t.Errorf("events %q, want %q", r.events(in.TaskID), want)
	}
	if n := r.count("SELECT count(*) FROM event WHERE partition_key = ? AND json_extract(source, '$.run_id') = ?", string(in.TaskID), string(got.ID)); n != 3 {
		t.Errorf("%d of X's events name the run, want all 3", n)
	}
	if n := r.count("SELECT count(*) FROM setup_run WHERE worktree_id = ?", string(in.Repos[0].WorktreeID)); n != 1 {
		t.Errorf("%d setup runs for backend, want 1", n)
	}
	if n := r.count("SELECT count(*) FROM setup_run WHERE worktree_id = ?", string(in.Repos[1].WorktreeID)); n != 0 {
		t.Errorf("%d setup runs for frontend, which has no setup; want none", n)
	}
	want := []string{"settings as user", "open session X, setup [backend=true] as user", "open backend's setup window, run set true as user"}
	if !reflect.DeepEqual(r.f.calls, want) {
		t.Errorf("steps called %q\nwant %q", r.f.calls, want)
	}
	if !exists(filepath.Join(in.Folder, ".claude", "settings.json")) {
		t.Error("no task settings")
	}
}

// Settings that can't write the task's settings file warn, and the add
// goes on: the task is made without them. An undo then finds no file of
// wisp's to remove.
func TestSettingsItCantWriteAreAWarning(t *testing.T) {
	r := newRig(t)
	r.f.unwritable = true
	in := r.newTask("X", "backend")
	file := filepath.Join(in.Folder, ".claude", "settings.json")

	got, err := r.add(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("add = %v, state %s; want completed", err, got.State)
	}
	if want := "wisp: warning: writing " + file + ": permission denied\n"; !strings.Contains(r.out.String(), want) {
		t.Errorf("add said %q, want %q", r.out.String(), want)
	}
	if exists(file) {
		t.Error("a settings file, want none")
	}

	r.fail = failAt("windows")
	y := r.newTask("Y", "backend")
	got, err = r.add(asUser, y)
	if got.State != run.Failed {
		t.Fatalf("add with windows failing = %v, state %s; want failed, undone", err, got.State)
	}
	if exists(y.Folder) {
		t.Errorf("the undo left %s", y.Folder)
	}
}

// A checkout that finds a worktree on the task's branch already at its
// path takes it as it is (worktree.Checkout may be tried again), but it
// can't tell that worktree is its own: the undo parks on it, and keeps it
// and its branch, as it does for a checkout a probe found done.
func TestUndoKeepsAWorktreeTheCheckoutFound(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	backend := in.Repos[0]
	boom := errors.New("failpoint: add/events failed")
	r.fail = func(_, name string) error {
		switch name {
		case "folder": // someone makes a worktree on X there meanwhile
			gittest.Run(t, backend.Dir, "worktree", "add", "-q", "-b", "X", backend.Path, "main")
		case "events":
			return boom
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked || !strings.Contains(got.Reason, "can't tell whether "+backend.Path) {
		t.Fatalf("add = %v, state %s, reason %q; want parked, as it can't tell the worktree is its own", err, got.State, got.Reason)
	}
	if !worktree.IsLinked(backend.Path) || r.branchAt("backend", "X") == "" {
		t.Error("the undo removed a worktree or a branch it found there")
	}
}

// The undo of a new task removes the links wisp made to its repos'
// skills, so its folder goes; a skill of yours there stays, and so does
// the folder that holds it.
func TestUndoOfANewTaskRemovesItsSkillLinks(t *testing.T) {
	for _, yours := range []bool{false, true} {
		t.Run(fmt.Sprint("yours=", yours), func(t *testing.T) {
			r := newRig(t)
			dir := filepath.Join(r.repos["backend"], ".claude", "skills", "psql")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: psql\n---\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gittest.Run(t, r.repos["backend"], "add", ".")
			gittest.Run(t, r.repos["backend"], "commit", "-q", "-m", "a skill")
			in := r.newTask("X", "backend")
			mine := filepath.Join(in.Folder, ".claude", "skills", "mine")
			r.fail = func(_, name string) error {
				switch {
				case name == "settings" && yours:
					return os.MkdirAll(mine, 0o755)
				case name == "windows":
					return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
				}
				return nil
			}
			linked := false
			r.f.during = func() { _, err := os.Lstat(filepath.Join(in.Folder, ".claude", "skills", "psql")); linked = err == nil }

			got, err := r.add(asUser, in)
			if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
				t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
			}
			if !linked {
				t.Fatal("the add linked no skill, so this test tests nothing")
			}
			if yours {
				_, err := os.Lstat(filepath.Join(in.Folder, ".claude", "skills", "psql"))
				if !exists(mine) || err == nil {
					t.Errorf("yours kept %v, wisp's link kept %v; want yours kept and wisp's gone", exists(mine), err == nil)
				}
				return
			}
			if exists(in.Folder) {
				entries, _ := os.ReadDir(filepath.Join(in.Folder, ".claude", "skills"))
				t.Errorf("the task folder was left behind; .claude/skills holds %v", entries)
			}
		})
	}
}

// A checkout that fails on something at its path that isn't a worktree
// on the task's branch can't be told apart from one that made it: the
// undo parks, saying what is there and git's error, and keeps it.
func TestAFailedCheckoutParksSayingWhatItFound(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	backend := in.Repos[0]
	r.fail = func(_, name string) error {
		if name == "folder" { // someone puts a folder of theirs there
			if err := os.MkdirAll(backend.Path, 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(backend.Path, "notes"), nil, 0o644)
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked {
		t.Fatalf("add = %v, state %s; want parked", err, got.State)
	}
	for _, part := range []string{
		"couldn't tell whether checkout:backend happened: " + backend.Path + " holds something that isn't a worktree on X ",
		"(it failed: creating the backend worktree: ",
		"; clear it and run wisp workflow cancel " + got.DisplayID + ", or wisp workflow cancel --abandon " + got.DisplayID,
	} {
		if !strings.Contains(got.Reason, part) {
			t.Errorf("reason %q\nsays no %q", got.Reason, part)
		}
	}
	if !exists(filepath.Join(backend.Path, "notes")) {
		t.Error("the undo removed what it found at the path")
	}
}

// The undo of a join puts the task's outcome line back only while it is
// still the one the add set: a line you set since is yours, and stays.
func TestUndoKeepsAnOutcomeLineSetSince(t *testing.T) {
	r := newRig(t)
	p := r.newTask("P", "backend")
	p.About = "before"
	r.made(p)
	in := r.join(p, "frontend")
	in.About = "the add's"
	r.fail = func(_, name string) error {
		switch name {
		case "settings":
			_, err := task.SetAboutIn(actor.With(context.Background(), asUser), r.st.DB, p.TaskID, "yours")
			return err
		case "windows":
			return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if x, err := task.FindTask(r.st, "P"); err != nil || x == nil || x.About != "yours" {
		t.Errorf("P = %+v, %v; want your outcome line kept", x, err)
	}
}

// The undo of a new task removes its settings file only when it holds
// what the add wrote: one you changed since parks the run, and stays.
func TestUndoKeepsSettingsYouChanged(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	file := filepath.Join(in.Folder, ".claude", "settings.json")
	r.fail = func(_, name string) error {
		switch name {
		case "settings":
			return os.WriteFile(file, []byte("{\"yours\": true}\n"), 0o644)
		case "windows":
			return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked || !strings.Contains(got.Reason, file+" has changed since wisp wrote it") {
		t.Fatalf("add = %v, state %s, reason %q; want parked, the settings changed", err, got.State, got.Reason)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "{\"yours\": true}\n" {
		t.Errorf("settings = %q, %v; want yours kept", b, err)
	}
}

// A failed checkout undoes the add: what each done activity made goes,
// and so does the failed checkout's own worktree, which its probe finds.
func TestAFailedCheckoutIsUndone(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend", "frontend")
	boom := errors.New("failpoint: add/checkout:frontend failed")
	r.fail = func(_, name string) error {
		if name == "checkout:frontend" {
			return boom
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if err != boom || got.State != run.Failed {
		t.Fatalf("add = %v, state %s; want the failpoint's error, failed", err, got.State)
	}
	for _, rp := range in.Repos {
		if exists(rp.Path) || r.branchAt(rp.RepoName, "X") != "" {
			t.Errorf("%s: worktree there %v, branch at %q; want both gone", rp.RepoName, exists(rp.Path), r.branchAt(rp.RepoName, "X"))
		}
		if out := gittest.Run(t, rp.Dir, "worktree", "list"); strings.Contains(out, rp.Path) {
			t.Errorf("git still lists %s:\n%s", rp.Path, out)
		}
	}
	for _, table := range []string{"task", "worktree", "task_member", "session"} {
		if n := r.count("SELECT count(*) FROM " + table); n != 0 {
			t.Errorf("%d %s rows, want none", n, table)
		}
	}
	if exists(in.Folder) {
		t.Error("the task's folder is still there")
	}
	// The undo records what it removed, with the records, and nothing says
	// they were added: the events activity never ran.
	if want := []string{"worktree_removed backend", "worktree_removed frontend", "task_removed"}; !reflect.DeepEqual(r.events(in.TaskID), want) {
		t.Errorf("events %q, want %q", r.events(in.TaskID), want)
	}
}

// What you do in a new worktree while wisp add still opens windows is
// yours: a cancel then parks the run rather than undo the checkout.
func TestUndoKeepsAWorktreeYouChanged(t *testing.T) {
	testUndoKeepsYourWork(t, "has changes", func(t *testing.T, path string) {
		if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
			t.Error(err)
		}
	})
}

func TestUndoKeepsACommitYouMade(t *testing.T) {
	testUndoKeepsYourWork(t, "has commits wisp didn't make", func(t *testing.T, path string) {
		gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "mine")
	})
}

func testUndoKeepsYourWork(t *testing.T, conflict string, change func(t *testing.T, path string)) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	backend := in.Repos[0].Path
	r.f.during = func() {
		change(t, backend)
		r.sig <- run.Cancel // Ctrl-C while the windows open
	}

	got, err := r.add(asUser, in)
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked {
		t.Fatalf("add = %v, state %s; want parked", err, got.State)
	}
	if !strings.Contains(got.Reason, "undoing checkout:backend would lose work") || !strings.Contains(got.Reason, conflict) {
		t.Errorf("reason %q, want the checkout's conflict, %q", got.Reason, conflict)
	}
	head := r.branchAt("backend", "X")
	if !worktree.IsLinked(backend) || head == "" || worktree.Branch(backend) != "X" {
		t.Errorf("after the park: worktree kept %v, branch at %q; want both kept", worktree.IsLinked(backend), head)
	}
	if n := r.count("SELECT count(*) FROM worktree WHERE id = ?", string(in.Repos[0].WorktreeID)); n != 1 {
		t.Error("backend's record went")
	}
	if n := r.count("SELECT count(*) FROM task WHERE id = ?", string(in.TaskID)); n != 1 {
		t.Error("X's record went")
	}
}

func TestUndoOfAJoinKeepsTheTask(t *testing.T) {
	testUndoOfAJoin(t, asUser)
}

// Finding 19: an agent may undo its own add to its own task, though it
// may not remove the task.
func TestUndoOfAnAgentsJoinToItsOwnTask(t *testing.T) {
	testUndoOfAJoin(t, actor.Actor{Kind: actor.Agent, Task: "P", Pane: "qid::pane:p"})
}

func testUndoOfAJoin(t *testing.T, by actor.Actor) {
	r := newRig(t)
	p := r.made(r.newTask("P", "backend"))
	if by.Kind == actor.Agent {
		by.TaskID = string(p.TaskID)
	}
	in := r.join(p, "frontend")
	in.Agent = by.Kind == actor.Agent
	in.Repos[0].HasSetup = true
	in.About = "joined"
	r.fail = func(_, name string) error {
		if name == "windows" {
			return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
		}
		return nil
	}

	got, err := r.add(by, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s; want the failpoint's conflict, failed", err, got.State)
	}
	frontend := in.Repos[0]
	if exists(frontend.Path) || r.branchAt("frontend", "P") != "" {
		t.Errorf("frontend: worktree there %v, branch at %q; want both gone", exists(frontend.Path), r.branchAt("frontend", "P"))
	}
	if n := r.count("SELECT count(*) FROM worktree WHERE id = ?", string(frontend.WorktreeID)); n != 0 {
		t.Error("frontend's record is still there")
	}
	if n := r.count("SELECT count(*) FROM setup_run"); n != 0 {
		t.Errorf("%d setup runs, want frontend's gone", n)
	}
	if x, err := task.FindTask(r.st, "P"); err != nil || x == nil || x.ID != p.TaskID || x.About != "" {
		t.Errorf("P = %+v, %v; want it kept, with no outcome line", x, err)
	}
	backend := p.Repos[0]
	if !worktree.IsLinked(backend.Path) || r.count("SELECT count(*) FROM task_member WHERE worktree_id = ?", string(backend.WorktreeID)) != 1 {
		t.Error("P's backend worktree or its member row went")
	}
	if _, err := session.Get(r.st, p.TaskID.Qid()); err != nil {
		t.Errorf("P's session: %v; want it kept", err)
	}
	if !exists(p.Folder) || !exists(filepath.Join(p.Folder, ".claude", "settings.json")) {
		t.Error("P's folder or its settings went")
	}
}

func TestEveryAddActivityRefusesWithoutACaller(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	in.Repos[0].HasSetup = true
	in.About, in.Brief = "ship it", "# Ship it\n"
	args, err := json.Marshal(stepArgs{In: in, Repo: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range workflow(r.f.steps()).Activities {
		tx, err := r.st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Do(context.Background(), activity.Call{Args: args, Outputs: map[string]json.RawMessage{}, Tx: tx, Out: os.Stderr, Stdout: io.Discard})
		_ = tx.Rollback()
		if !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
	if len(r.f.calls) != 0 || exists(in.Folder) || exists(in.Repos[0].Path) {
		t.Errorf("a step ran with no caller: calls %q, folder made %v, worktree made %v", r.f.calls, exists(in.Folder), exists(in.Repos[0].Path))
	}
}

// A setup step's output with no run (migration 23 removed a gone run's,
// and a probe's happened leaves none) opens no setup window: there is no
// run for it to type.
func TestASetupWindowWithNoRunIsNotOpened(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	in.Repos[0].HasSetup = true
	args, err := json.Marshal(stepArgs{In: in, Repo: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{`{"took_block":false}`, ``} {
		outputs := map[string]json.RawMessage{"setup:backend": json.RawMessage(out)}
		if _, err := setupWindow(r.f.steps()).Do(actor.With(context.Background(), asUser),
			activity.Call{Args: args, Outputs: outputs, Out: io.Discard, Stdout: io.Discard}); err != nil {
			t.Errorf("setup output %q: %v, want no error", out, err)
		}
	}
	if len(r.f.calls) != 0 {
		t.Errorf("calls %q, want no setup window opened", r.f.calls)
	}
}

func TestAnAgentsAddOutsideItsScopeIsRefusedAtRecords(t *testing.T) {
	r := newRig(t)
	p := r.made(r.newTask("P", "backend"))
	u := r.made(r.newTask("U", "backend"))
	in := r.join(u, "frontend")
	in.Agent = true
	before := r.count("SELECT count(*) FROM worktree")

	got, err := r.add(actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(p.TaskID)}, in)
	if errs.CodeOf(err) != errs.RefusedForAgent || got.State != run.Failed {
		t.Fatalf("add = %v, state %s; want refused_for_agent, failed", err, got.State)
	}
	if a := got.Activities[0]; a.Name != "records" || a.State != activity.Pending || !strings.Contains(a.Error, "agents can't add a repo to that task") {
		t.Errorf("records = %s %q; want pending with the refusal", a.State, a.Error)
	}
	for _, a := range got.Activities[1:] {
		if a.State != activity.Pending {
			t.Errorf("%s is %s, want pending: nothing after records runs", a.Name, a.State)
		}
	}
	if n := r.count("SELECT count(*) FROM worktree"); n != before || exists(in.Repos[0].Path) || r.branchAt("frontend", "U") != "" {
		t.Errorf("a refused add changed something: %d worktree rows (want %d), worktree made %v", n, before, exists(in.Repos[0].Path))
	}
}

// A checkout cut short is found done by its probe, with no output: wisp
// can't tell the worktree at the path from one someone else made there on
// the branch. Undoing it then parks, and removes nothing; once you have
// removed the worktree yourself, the undo goes on, keeping the branch.
func TestUndoOfACheckoutFoundDoneParks(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	backend := in.Repos[0]
	e := r.engine()
	started, err := e.Start(actor.With(context.Background(), asUser), run.Begin{
		Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: in.Name, Input: in, MakesTask: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The process stopped during the checkout; a worktree on X is there,
	// made by someone else; then the run is cancelled.
	if err := os.MkdirAll(in.Folder, 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, backend.Dir, "worktree", "add", "-q", "-b", "X", backend.Path, "main")
	for _, q := range []string{
		"UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND name IN ('records', 'folder')",
		"UPDATE workflow_activity SET state = 'started' WHERE run_id = ? AND name = 'checkout:backend'",
		"UPDATE workflow_run SET cancel = 1 WHERE id = ?",
	} {
		if _, err := r.st.DB.Exec(q, string(started.ID)); err != nil {
			t.Fatal(err)
		}
	}

	got, err := e.Execute(context.Background(), started.ID, nil)
	var parked *run.ParkedError
	if !errors.As(err, &parked) || got.State != run.Parked || !strings.Contains(got.Reason, "can't tell whether "+backend.Path) {
		t.Fatalf("cancel = %v, state %s, reason %q; want parked, as it can't tell the worktree is its own", err, got.State, got.Reason)
	}
	if !worktree.IsLinked(backend.Path) || r.branchAt("backend", "X") == "" {
		t.Fatal("the undo removed a worktree or a branch it can't tell it made")
	}

	// You remove it; resuming finishes the undo, and keeps the branch.
	gittest.Run(t, backend.Dir, "worktree", "remove", backend.Path)
	got, err = e.Execute(context.Background(), started.ID, nil)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("resume = %v, state %s; want cancelled", err, got.State)
	}
	if r.branchAt("backend", "X") == "" || exists(in.Folder) {
		t.Errorf("after the undo: branch kept %v, folder there %v; want the branch kept, the folder gone",
			r.branchAt("backend", "X") != "", exists(in.Folder))
	}
}

// A file git ignores, such as node_modules, which you dropped into the
// new worktree before the add was undone, isn't deleted with it: the undo
// moves the worktree into the trash (ruling 156), which the purge empties
// later, and git forgets it.
func TestUndoMovesTheWorktreeIntoTheTrash(t *testing.T) {
	r := newRig(t)
	in := r.newTask("X", "backend")
	in.TrashDir = filepath.Join(r.root, "tasks", ".trash")
	backend := in.Repos[0].Path
	exclude := filepath.Join(r.repos["backend"], ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.f.during = func() {
		if err := os.MkdirAll(filepath.Join(backend, "node_modules"), 0o755); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(filepath.Join(backend, "node_modules", "dep.js"), []byte("mine\n"), 0o644); err != nil {
			t.Error(err)
		}
		r.sig <- run.Cancel
	}

	got, err := r.add(asUser, in)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("add = %v, state %s; want cancelled", err, got.State)
	}
	if exists(backend) || r.branchAt("backend", "X") != "" {
		t.Errorf("worktree there %v, branch at %q; want both gone", exists(backend), r.branchAt("backend", "X"))
	}
	if out := gittest.Run(t, r.repos["backend"], "worktree", "list"); strings.Contains(out, backend) {
		t.Errorf("git still lists %s:\n%s", backend, out)
	}
	kept, _ := filepath.Glob(filepath.Join(in.TrashDir, "backend-X-*", "node_modules", "dep.js"))
	if len(kept) != 1 {
		t.Errorf("the trash holds %q of node_modules/dep.js, want it once", kept)
	}
}
