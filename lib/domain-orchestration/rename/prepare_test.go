package rename

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/git/gittest"
	"wisp/lib/gateway/tmux"
)

// prepareCfg is the config Prepare reads in these tests: every task under
// the rig's root, so a lone worktree isn't of the old layout.
func (r *rig) prepareCfg() Config { return Config{Task: taskconfig.Section{TasksDir: r.root}} }

// prepare is Prepare of req as by, from the rig's root.
func (r *rig) prepare(by actor.Actor, req Request) (Prepared, error) {
	return Prepare(actor.With(context.Background(), by), r.st, r.prepareCfg(), req, r.root)
}

// planned is the Input Prepare planned, its moves by repo.
func planned(t *testing.T, p Prepared) Input {
	t.Helper()
	in, ok := p.Begin.Input.(Input)
	if !ok {
		t.Fatalf("Begin.Input = %T, want Input", p.Begin.Input)
	}
	sort.Slice(in.Moves, func(i, j int) bool { return in.Moves[i].Repo < in.Moves[j].Repo })
	return in
}

// asGitHasIt is in with each main checkout's links resolved, as git
// gives it.
func asGitHasIt(t *testing.T, in Input) Input {
	t.Helper()
	for i, mv := range in.Moves {
		dir, err := filepath.EvalSymlinks(mv.RepoDir)
		if err != nil {
			t.Fatal(err)
		}
		in.Moves[i].RepoDir = dir
	}
	return in
}

// Prepare plans the rename wisp rename did: the folder beside where it
// is, under the new name, each worktree moving with it, its repo's main
// checkout for git, and a lone worktree's session <repo>/<new>.
func TestPreparePlansTheRename(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile", "tools")
	p, err := r.prepare(asUser, Request{Ref: "X", To: "Y"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := planned(t, p), asGitHasIt(t, r.input(x, "Y", false)); !reflect.DeepEqual(got, want) {
		t.Errorf("Input = %+v\nwant %+v", got, want)
	}
	if p.Begin.Workflow != Name || p.Begin.LockKey != string(x.id) || p.Begin.TaskID != x.id.Qid() || p.Begin.Task != "X" ||
		len(p.Begin.Plan.Steps) != 5 || len(p.Lines) != 0 {
		t.Errorf("Prepared = %+v, want X's rename, saying nothing", p)
	}

	a := r.lone("mobile", "a")
	p, err = r.prepare(asUser, Request{Ref: "mobile/a", To: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := planned(t, p), asGitHasIt(t, r.input(a, "b", false)); !reflect.DeepEqual(got, want) || got.NewSession != "mobile/b" {
		t.Errorf("a lone worktree's Input = %+v\nwant %+v", got, want)
	}
}

// --branch renames each branch named as the task's worktrees are. One
// named otherwise is kept, and Prepare says so on stderr.
func TestPrepareRenamesOnlyTheBranchesOfTheTasksName(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile", "tools")
	gittest.Run(t, x.paths["tools"], "checkout", "-q", "-b", "other")
	p, err := r.prepare(asUser, Request{Ref: "X", To: "Y", Branch: true})
	if err != nil {
		t.Fatal(err)
	}
	in := planned(t, p)
	if !in.Moves[0].RenameBranch || in.Moves[1].RenameBranch {
		t.Errorf("moves = %+v, want mobile's branch renamed and tools' kept", in.Moves)
	}
	if want := []Line{{Text: "wisp: tools/X's branch is other, not X; it keeps it"}}; !reflect.DeepEqual(p.Lines, want) {
		t.Errorf("lines = %+v, want %+v", p.Lines, want)
	}
}

// A refused --branch rename still says which branch it keeps, before the
// refusal, as wisp rename said it: Prepare gives the lines with the
// conflict.
func TestARefusedBranchRenameSaysWhatItKeeps(t *testing.T) {
	r := newRig(t)
	r.makeTask("X", "mobile", "tools")
	gittest.Run(t, r.repos["mobile"], "branch", "Y")
	gittest.Run(t, r.tasks+"/X/tools", "checkout", "-q", "-b", "other")
	p, err := r.prepare(asUser, Request{Ref: "X", To: "Y", Branch: true})
	if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "mobile already has a branch Y") {
		t.Fatalf("Prepare = %v, want mobile's branch Y refused", err)
	}
	if want := []Line{{Text: "wisp: tools/X's branch is other, not X; it keeps it"}}; !reflect.DeepEqual(p.Lines, want) {
		t.Errorf("lines = %+v, want %+v", p.Lines, want)
	}
}

// Prepare refuses, before anything changes: a worktree (a task is
// renamed whole), no such task, the name it has, an agent's rename of its
// own task, and no caller.
func TestPrepareRefusesWhatWispRenameRefused(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "mobile")
	agent := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.id), Scope: actor.Scope{Tasks: []string{string(x.id)}}}
	for _, c := range []struct {
		name string
		by   actor.Actor
		req  Request
		code errs.Code
		text string
	}{
		{"a worktree", asUser, Request{Ref: "X/mobile", To: "Y"}, errs.Usage, "a task is renamed whole; wisp rename X <new> renames it"},
		{"no such task", asUser, Request{Ref: "nosuch", To: "Y"}, errs.NotFound, ""},
		{"its own name", asUser, Request{Ref: "X", To: "X"}, errs.Conflict, "X is already called X"},
		{"its agent", agent, Request{Ref: "X", To: "Y"}, errs.RefusedForAgent, ""},
	} {
		_, err := r.prepare(c.by, c.req)
		if errs.CodeOf(err) != c.code || c.text != "" && err.Error() != c.text {
			t.Errorf("%s: %v (code %q), want %q (code %q)", c.name, err, errs.CodeOf(err), c.text, c.code)
		}
	}
	if _, err := Prepare(context.Background(), r.st, r.prepareCfg(), Request{Ref: "X", To: "Y"}, r.root); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
}

// A run that holds the task is met before the rename is planned, as Start
// would meet it: parked, it is the parked error; else busy, which wispd's
// runner settles (an interrupted one it resumes).
func TestPrepareMeetsTheTasksHolder(t *testing.T) {
	for _, c := range []struct {
		state run.State
		check func(error) bool
	}{
		{run.Parked, func(err error) bool { p, ok := errors.AsType[*run.ParkedError](err); return ok && p.Held }},
		{run.Running, func(err error) bool { _, ok := errors.AsType[*run.BusyError](err); return ok }},
	} {
		r := newRig(t)
		x := r.makeTask("X", "mobile")
		id := qid.NewOf[qid.Run](time.Now())
		if err := run.Insert(r.st.DB, run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: Name, Version: Version,
			TaskID: x.id.Qid(), Task: "X", Caller: asUser, State: c.state}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.prepare(asUser, Request{Ref: "X", To: "Y"}); !c.check(err) {
			t.Errorf("with a %s holder: %v", c.state, err)
		}
	}
}

// Every collision is found before anything changes, and refused in one
// conflict that lists them: the new folder there, a task of the new name,
// a tmux session of it running, and a branch of it with --branch. The
// task's own session running is refused first: its agents hold the old
// paths.
func TestPrepareRefusesEveryCollisionAtOnce(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	r.makeTask("X", "mobile", "tools")
	r.makeTask("Y", "tools")
	gittest.Run(t, r.repos["mobile"], "branch", "Y")
	if err := os.MkdirAll(filepath.Join(r.tasks, "Y"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "Y", Window: "w", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	_, err := r.prepare(asUser, Request{Ref: "X", To: "Y", Branch: true})
	if errs.CodeOf(err) != errs.Conflict || !strings.HasPrefix(err.Error(), "can't rename X to Y:\n  ") {
		t.Fatalf("Prepare = %v, want the collisions", err)
	}
	for _, want := range []string{"tools/Y already exists", "a session called Y already exists", filepath.Join(r.tasks, "Y") + " already exists",
		"a tmux session called Y is running", "mobile already has a branch Y"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the conflict doesn't say %q:\n%v", want, err)
		}
	}

	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "w", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	const running = "X is running, and its agents and servers hold the old paths. Stop it first with wisp archive X; wisp resume Z brings it back after the rename"
	if _, err := r.prepare(asUser, Request{Ref: "X", To: "Z"}); errs.CodeOf(err) != errs.Conflict || err.Error() != running {
		t.Errorf("with X running = %v, want %q", err, running)
	}
}

// The folder moves beside where it is: the task's folder, or a lone
// worktree's, and for records from before sessions had a folder, the
// worktree.
func TestRenamedFolderKeepsTheParent(t *testing.T) {
	tk := &task.Worktree{Name: "feat-x", RepoName: "backend", Path: "/wt/feat-x/backend", Folder: "/wt/feat-x", InTask: true}
	if old, nw := renamedFolder(tk, "feat-y"); old != "/wt/feat-x" || nw != "/wt/feat-y" {
		t.Errorf("task: %q → %q", old, nw)
	}
	lone := &task.Worktree{Name: "a", RepoName: "backend", Path: "/wt/backend/a", Folder: "/wt/backend/a"}
	if old, nw := renamedFolder(lone, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("lone: %q → %q", old, nw)
	}
	bare := &task.Worktree{Name: "a", RepoName: "backend", Path: "/wt/backend/a"}
	if old, nw := renamedFolder(bare, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("no folder: %q → %q", old, nw)
	}
}
