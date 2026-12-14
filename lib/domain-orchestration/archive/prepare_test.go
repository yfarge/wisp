package archive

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
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/gateway/tmux"
	"wisp/lib/gateway/tmux/tmuxtest"
)

// prepareCfg is the config Prepare reads in these tests: tasks in the
// rig's tasks folder.
func (r *rig) prepareCfg() Config { return Config{Task: taskconfig.Section{TasksDir: r.tasks}} }

// prepare is Prepare of ref as by, from cwd.
func (r *rig) prepare(by actor.Actor, ref, cwd string) (Prepared, error) {
	return Prepare(actor.With(context.Background(), by), r.st, r.prepareCfg(), Request{Ref: ref}, cwd)
}

// A task is archived whole: named, or the one the caller's folder is in.
// Prepare plans the run wisp archive did, its session the task's name
// while none runs. A worktree, or a task that doesn't exist, is refused.
func TestPrepareArchivesAWholeTask(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	for _, c := range []struct{ ref, cwd string }{{"X", r.tasks}, {"", filepath.Join(r.tasks, "X", "backend")}} {
		p, err := r.prepare(asUser, c.ref, c.cwd)
		if err != nil {
			t.Fatalf("Prepare(%q) from %s: %v", c.ref, c.cwd, err)
		}
		in, ok := p.Begin.Input.(Input)
		if !ok || in != input(x) || p.Begin.Workflow != Name || p.Begin.LockKey != string(x.id) || p.Begin.TaskID != x.id.Qid() ||
			p.Begin.Task != "X" || len(p.Begin.Plan.Steps) != 3 || p.InOwnSession {
			t.Errorf("Prepare(%q) = %+v, want X's archive, watched", c.ref, p)
		}
	}
	const whole = "a task is archived whole; wisp archive X archives it"
	if _, err := r.prepare(asUser, "X/backend", r.tasks); errs.CodeOf(err) != errs.Usage || err.Error() != whole {
		t.Errorf("Prepare of a worktree = %v, want %q", err, whole)
	}
	if _, err := r.prepare(asUser, "nosuch", r.tasks); errs.CodeOf(err) != errs.NotFound {
		t.Errorf("Prepare of no task = %v, want not found", err)
	}
}

// Prepare asks the policy as the caller, before anything: an agent may
// not archive its own task, and with no caller nothing is planned.
func TestPrepareChecksThePolicyAsTheCaller(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	agent := actor.Actor{Kind: actor.Agent, Task: "X", TaskID: string(x.id), Scope: actor.Scope{Tasks: []string{string(x.id)}}}
	const refused = "agents can't archive a task: it stops every agent in the task; ask the user"
	if _, err := r.prepare(agent, "X", r.tasks); errs.CodeOf(err) != errs.RefusedForAgent || err.Error() != refused {
		t.Errorf("X's agent's archive of X = %v, want %q", err, refused)
	}
	if _, err := Prepare(context.Background(), r.st, r.prepareCfg(), Request{Ref: "X"}, r.tasks); !errors.Is(err, check.ErrNoCaller) {
		t.Errorf("with no caller = %v, want ErrNoCaller", err)
	}
}

// A run that holds the task is met before the archive is planned, as Start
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
		x := r.makeTask("X", "backend")
		id := qid.NewOf[qid.Run](time.Now())
		if err := run.Insert(r.st.DB, run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: Name, Version: Version,
			TaskID: x.id.Qid(), Task: "X", Caller: asUser, State: c.state}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.prepare(asUser, "X", r.tasks); !c.check(err) {
			t.Errorf("with a %s holder: %v", c.state, err)
		}
	}
}

// A running session of the task's name with no tag, as sessions made
// before they were tagged have, is tagged with the task's id first: the
// run's stop stops only the tagged session, and wisp archive stops it, as
// it always has. Its name is the run's session.
func TestPrepareTagsAnUntaggedSessionOfTheTasksName(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", "")
	p, err := r.prepare(asUser, "X", r.tasks)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Tagged(x.id.Qid()); got != "X" {
		t.Errorf("the session tagged with X's id is %q, want X", got)
	}
	if in := p.Begin.Input.(Input); in.Session != "X" {
		t.Errorf("Input = %+v, want X's session", in)
	}
}

// From a pane of the task's running session, the archive is in its own
// session: the client leaves the run to wispd, which switches the
// terminal away as it stops the session. With no other session to switch
// to, it is refused before anything changes, as before. From another
// session, or a pane of another tmux server with the same id, it isn't.
func TestPrepareTellsAnArchiveInItsOwnSession(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	paneIn := func(target string) string {
		out, err := tmux.DisplayMessage(target, "#{pane_id}")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	socket, err := tmux.DisplayMessage("=X:", "#{socket_path}")
	if err != nil {
		t.Fatal(err)
	}
	inTmux := "TMUX=" + strings.TrimSpace(socket) + ",1,0"
	from := func(env ...string) (Prepared, error) {
		ctx := stdio.WithEnv(actor.With(context.Background(), asUser), env)
		return Prepare(ctx, r.st, r.prepareCfg(), Request{Ref: "X"}, r.tasks)
	}

	const alone = "couldn't switch away to stop the session: no other tmux session to switch to"
	if _, err := from(inTmux, "TMUX_PANE="+paneIn("=X:")); errs.CodeOf(err) != errs.Internal || err == nil || err.Error() != alone {
		t.Errorf("from X's pane with no other session = %v, want %q", err, alone)
	}
	if r.archived(x)["backend"] {
		t.Error("the refused archive archived X")
	}
	openSession(t, "other", "")
	if p, err := from(inTmux, "TMUX_PANE="+paneIn("=X:")); err != nil || !p.InOwnSession {
		t.Errorf("from X's pane = %+v, %v; want it in its own session", p, err)
	}
	if p, err := from(inTmux, "TMUX_PANE="+paneIn("=other:")); err != nil || p.InOwnSession {
		t.Errorf("from another session = %+v, %v; want it watched", p, err)
	}
	theirs := tmuxtest.OtherServerWithPane(t, paneIn("=X:"))
	if p, err := from("TMUX="+theirs+",1,0", "TMUX_PANE="+paneIn("=X:")); err != nil || p.InOwnSession {
		t.Errorf("from a pane of another server = %+v, %v; want it watched", p, err)
	}
}
