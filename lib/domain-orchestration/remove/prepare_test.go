package remove

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-setup/runs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/tmux"
	"wisp/lib/gateway/tmux/tmuxtest"
)

// prepareCfg is the config Prepare reads in these tests: tasks in the
// rig's tasks folder, on main.
func (r *rig) prepareCfg() Config {
	return Config{Task: taskconfig.Section{TasksDir: r.tasks}, Worktree: worktreeconfig.Section{DefaultBaseRef: "main"}}
}

// prepare is Prepare of req as by, from the rig's root.
func (r *rig) prepare(by actor.Actor, req Request) (Prepared, error) {
	return Prepare(actor.With(context.Background(), by), r.st, r.prepareCfg(), req, r.root)
}

// <task> removes the whole task; <task>/<repo> one worktree, the task
// staying. Prepare plans the remove as wisp remove did: the task's
// folder, its trash, the purge's log, the base ref, and every other
// worktree's path.
func TestPrepareRemovesAWholeTaskOrOneWorktree(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	y := r.makeTask("Y", "backend")

	p, err := r.prepare(asUser, Request{Ref: "X", DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	in, ok := p.Begin.Input.(Input)
	if !ok || p.Begin.Workflow != Name || p.Begin.LockKey != string(x.id) || p.Begin.TaskID != x.id.Qid() || p.Begin.Task != "X" {
		t.Fatalf("Begin = %+v, want X's remove", p.Begin)
	}
	if !in.TaskGoes || len(in.Targets) != 2 || in.Folder != x.folder || !in.DeleteBranch || in.BaseRef != "main" ||
		in.TrashDir != filepath.Join(r.tasks, ".trash") || in.PurgeLog != filepath.Join(runs.LogDir(r.st), "purge.log") {
		t.Errorf("Input = %+v, want the whole of X, into the tasks folder's trash", in)
	}
	if len(in.Others) != 1 || in.Others[0] != y.worktrees["backend"].Path {
		t.Errorf("Others = %q, want Y's backend", in.Others)
	}
	if got := stepNames(p.Begin.Plan); len(got) == 0 || got[0] != "teardown:backend" {
		t.Errorf("plan = %q, want Plan's", got)
	}
	if p.InOwnSession || len(p.Lines) != 0 {
		t.Errorf("from outside tmux: InOwnSession %v, lines %+v; want neither", p.InOwnSession, p.Lines)
	}

	p, err = r.prepare(asUser, Request{Ref: "X/frontend"})
	if err != nil {
		t.Fatal(err)
	}
	in = p.Begin.Input.(Input)
	if in.TaskGoes || len(in.Targets) != 1 || in.Targets[0].Address != "X/frontend" || in.Targets[0].Branch != "" {
		t.Errorf("Input = %+v, want X/frontend alone, the task staying", in)
	}
	if got := in.Targets[0]; realPath(got.RepoDir) != realPath(r.repos["frontend"]) || got.TeardownDir != x.worktrees["frontend"].Path {
		t.Errorf("target = %+v, want frontend's repo, and teardown in its worktree", got)
	}
}

// Prepare asks the policy as the caller, before anything: an agent may
// not remove its own task, nor force a remove.
func TestPrepareChecksThePolicyAsTheCaller(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	agent := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.id), Scope: actor.Scope{Tasks: []string{string(x.id)}}}
	for _, c := range []struct {
		req  Request
		want string
	}{
		{Request{Ref: "X"}, "agents can't remove a whole task, or its last worktree"},
		{Request{Ref: "X/frontend"}, "their task's agents didn't add it"},
		{Request{Ref: "X/frontend", Force: true}, "agents can't"},
	} {
		if _, err := r.prepare(agent, c.req); errs.CodeOf(err) != errs.RefusedForAgent || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v as X's agent = %v, want refused: %q", c.req, err, c.want)
		}
	}
	if _, err := Prepare(context.Background(), r.st, r.prepareCfg(), Request{Ref: "X"}, r.root); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
}

// Work a remove would lose is refused before anything changes, unless
// forced; an unknown task is not found.
func TestPrepareRefusesWhatWouldLoseWork(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	write(t, filepath.Join(x.worktrees["backend"].Path, "new.txt"), "work")
	if _, err := r.prepare(asUser, Request{Ref: "X"}); errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "X/backend") {
		t.Errorf("with uncommitted work = %v, want a conflict naming X/backend", err)
	}
	if _, err := r.prepare(asUser, Request{Ref: "X", Force: true}); err != nil {
		t.Errorf("forced = %v, want it planned", err)
	}
	if _, err := r.prepare(asUser, Request{Ref: "nosuch"}); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("an unknown task = %v, want not found", err)
	}
}

// A run that holds the task is met before the remove is planned, as Start
// would meet it (Decisions 12 and 14): parked, it is the parked error;
// else busy, which wispd's runner settles (an interrupted one it resumes).
func TestPrepareMeetsTheTasksHolder(t *testing.T) {
	for _, c := range []struct {
		state run.State
		check func(error) bool
	}{
		{run.Parked, func(err error) bool { p, ok := errors.AsType[*run.ParkedError](err); return ok && p.Held }},
		{run.Running, func(err error) bool { _, ok := errors.AsType[*run.BusyError](err); return ok }},
	} {
		r := newRig(t)
		x := r.makeTask("X", "backend")
		id := qid.NewOf[qid.Run](time.Now())
		if err := run.Insert(r.st.DB, run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: Name, Version: Version,
			TaskID: x.id.Qid(), Task: "X", Caller: asUser, State: c.state}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.prepare(asUser, Request{Ref: "X"}); !c.check(err) {
			t.Errorf("with a %s holder: %v", c.state, err)
		}
	}
}

// A tmux that fails while Prepare reads the task's session is the error:
// the remove isn't planned as if no session ran.
func TestPrepareFailsOnATmuxError(t *testing.T) {
	r := newRig(t)
	r.makeTask("X", "backend")
	failingTmux(t)
	if _, err := r.prepare(asUser, Request{Ref: "X"}); err == nil || !strings.Contains(err.Error(), "lost server") {
		t.Errorf("Prepare = %v, want tmux's error", err)
	}
}

// From a pane of the task's session, a remove that stops the session, or
// closes the pane's window, is in its own session: Prepare says what it
// removes, and the client leaves the run to wispd. From another window,
// or with the session staying and its own window too, it isn't.
func TestPrepareTellsARemoveInItsOwnSession(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	paneOf := func(window string) string {
		out, err := tmux.DisplayMessage("=X:"+window, "#{pane_id}")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "other", Window: "w", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	inTmux := "TMUX=" + socketOf(t, "=X:agent") + ",1,0"
	for _, c := range []struct {
		name, ref, window string
		want              bool
		lines             []Line
	}{
		{"the whole task, from its agent window", "X", "agent", true,
			[]Line{{Text: "wisp: removing X/backend", Stdout: true}, {Text: "wisp: removing X/frontend", Stdout: true}}},
		{"a repo, from its own window", "X/backend", "backend:terminal", true, []Line{{Text: "wisp: removing X/backend", Stdout: true}}},
		{"a repo, from another repo's window", "X/backend", "frontend:terminal", false, nil},
		{"a repo, from the agent window", "X/backend", "agent", false, nil},
	} {
		ctx := stdio.WithEnv(actor.With(context.Background(), asUser), []string{inTmux, "TMUX_PANE=" + paneOf(c.window)})
		p, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Ref: c.ref, Force: true}, r.root)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.InOwnSession != c.want || !slicesEqual(p.Lines, c.lines) {
			t.Errorf("%s: InOwnSession %v, lines %+v; want %v, %+v", c.name, p.InOwnSession, p.Lines, c.want, c.lines)
		}
	}
	// The task's session going, with no other session to switch the
	// terminal to, is refused before anything changes, as before.
	if err := tmux.KillSession("other"); err != nil {
		t.Fatal(err)
	}
	ctx := stdio.WithEnv(actor.With(context.Background(), asUser), []string{inTmux, "TMUX_PANE=" + paneOf("agent")})
	const want = "failed to switch away from session: no other tmux session to switch to"
	if _, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Ref: "X", Force: true}, r.root); err == nil || err.Error() != want {
		t.Errorf("with no other session = %v, want %q", err, want)
	}
}

// Pane ids repeat across tmux servers: a caller in a pane of another
// server, whose id a pane of the task's session has in wisp's, isn't in
// the task's session, and its remove is watched.
func TestPrepareTellsAPaneOfAnotherTmuxServerFromTheTasks(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	r.openSession(x)
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "other", Window: "w", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	pane, err := tmux.DisplayMessage("=X:agent", "#{pane_id}")
	if err != nil {
		t.Fatal(err)
	}
	pane = strings.TrimSpace(pane)
	theirs := tmuxtest.OtherServerWithPane(t, pane)
	ctx := stdio.WithEnv(actor.With(context.Background(), asUser), []string{"TMUX=" + theirs + ",1,0", "TMUX_PANE=" + pane})
	p, err := Prepare(ctx, r.st, r.prepareCfg(), Request{Ref: "X", Force: true}, r.root)
	if err != nil || p.InOwnSession || len(p.Lines) != 0 {
		t.Errorf("from pane %s of another server: InOwnSession %v, lines %+v, err %v; want neither", pane, p.InOwnSession, p.Lines, err)
	}
}

func slicesEqual(a, b []Line) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// An agent may remove a worktree of its own task only when its task's
// agents added it, as added_by says; one of a sub task whoever added it;
// and nothing outside its scope. Migration 17 gave each older worktree the
// added_by of its newest worktree_added event, renamed tasks and the user
// adding a repo again included (lib/gateway/sqlite's
// TestMigration17RecordsWhoAddedEachWorktree), so these cases are what
// the old event rule decided for it.
func TestAnAgentRemovesOnlyWhatItsTasksAgentsAdded(t *testing.T) {
	feat, other, sub := qidtest.ID[qid.Task](1), qidtest.ID[qid.Task](2), qidtest.ID[qid.Task](3)
	scope := actor.Scope{Tasks: []string{string(feat), string(sub)}}
	agentOf := actor.Actor{Kind: actor.Agent, Task: "feat", TaskID: string(feat), Scope: scope}
	byAgentOf := func(id task.ID) worktree.AddedBy { return worktree.AddedBy{Kind: actor.Agent, TaskID: string(id)} }
	const notAdded, outside = "their task's agents didn't add it", "it's outside their task and its sub tasks"
	for _, c := range []struct {
		name    string
		by      actor.Actor
		in      task.ID
		addedBy worktree.AddedBy
		wantErr string // "" allows the removal
	}{
		{"its task's agent added it", agentOf, feat, byAgentOf(feat), ""},
		// A worktree added since 3f-1 records the acting task's id, whatever
		// its session is called in tmux; the old rule compared names, and
		// refused this one.
		{"its task's agent added it, its session named otherwise", actor.Actor{Kind: actor.Agent, Task: "renamed-in-tmux", TaskID: string(feat), Scope: scope},
			feat, byAgentOf(feat), ""},
		{"you added it", agentOf, feat, worktree.AddedBy{Kind: actor.User}, notAdded},
		{"another task's agent added it", agentOf, feat, byAgentOf(other), notAdded},
		{"an agent of a task not known added it", agentOf, feat, worktree.AddedBy{Kind: actor.Agent}, notAdded},
		{"who added it isn't known", agentOf, feat, worktree.AddedBy{}, notAdded},
		{"it's in a sub task, which you added", agentOf, sub, worktree.AddedBy{Kind: actor.User}, ""},
		{"it's in another task, which its agent added", agentOf, other, byAgentOf(other), outside},
		{"the agent is of another task", actor.Actor{Kind: actor.Agent, Task: "other", TaskID: string(other), Scope: actor.Scope{Tasks: []string{string(other)}}},
			feat, byAgentOf(feat), outside},
		{"the agent has no task", actor.Actor{Kind: actor.Agent}, feat, byAgentOf(feat), outside},
	} {
		w := &task.Worktree{ID: qidtest.ID[qid.Worktree](9), TaskID: c.in, RepoName: "backend", InTask: true, AddedBy: c.addedBy}
		err := check.CheckActor(c.by, "worktree", "remove", worktreeFacts(w))
		if c.wantErr == "" && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want one saying %q", c.name, err, c.wantErr)
		}
	}
}

// realPath is path with its links resolved: a temp folder's /var is
// /private/var.
func realPath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}
