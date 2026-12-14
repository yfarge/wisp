package resume

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/gateway/tmux"
)

// prepare is Prepare of ref as by, from the rig's root.
func (r *rig) prepare(by actor.Actor, req Request) (Prepared, error) {
	return Prepare(actor.With(context.Background(), by), r.st, Config{Task: taskconfig.Section{TasksDir: r.tasks}}, req, filepath.Dir(r.tasks))
}

// holds stores run n of workflow, in state, holding m.
func (r *rig) holds(m made, n uint64, workflow string, state run.State, owner run.Owner) {
	r.t.Helper()
	id := qidtest.ID[qid.Run](n)
	at := time.Now().UTC()
	x := run.Run{ID: id, DisplayID: id.DisplayID(), Workflow: workflow, Version: 1, TaskID: m.id.Qid(), Task: m.name,
		Caller: asUser, State: state, Owner: owner, StartedAt: at, UpdatedAt: at,
		Activities: []activity.Row{{Seq: 1, Name: "one", Kind: activity.Checked, State: activity.Started, StartedAt: at}}}
	if err := run.Insert(r.st.DB, x); err != nil {
		r.t.Fatal(err)
	}
}

// Prepare plans a resume of the task: its run, which takes the task's
// lock, and the session to attach to once it completes.
func TestPreparePlansTheResume(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	got, err := r.prepare(asUser, Request{Ref: "X"})
	if err != nil {
		t.Fatal(err)
	}
	b := got.Begin
	if b.Workflow != Name || b.LockKey != string(x.id) || b.TaskID != x.id.Qid() || b.Task != "X" || got.Attach != "X" || got.NoRun {
		t.Errorf("Prepare = %+v, want a resume of X, locking it, attaching to X", got)
	}
	if in, ok := b.Input.(Input); !ok || in != (Input{TaskID: x.id, Task: "X"}) {
		t.Errorf("the run's input = %+v, want X's", b.Input)
	}
}

// A task whose worktree is gone is refused before the run that holds it
// is met: there is nothing to resume, whatever that run does.
func TestPrepareRefusesAGoneWorktreeBeforeItsHolder(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend", "frontend")
	r.holds(x, 1, "archive", run.Parked, run.Owner{})
	if err := os.RemoveAll(filepath.Join(r.tasks, "X", "frontend")); err != nil {
		t.Fatal(err)
	}
	_, err := r.prepare(asUser, Request{Ref: "X"})
	if errs.CodeOf(err) != errs.NotFound || err.Error() != "the worktree of frontend/X no longer exists" {
		t.Errorf("Prepare = %v, want the worktree gone", err)
	}
}

// A run that holds the task is met: a parked one is its parked error,
// held; one under way, or cut short, is busy, for wispd to meet.
func TestPrepareMeetsTheHolder(t *testing.T) {
	r := newRig(t)
	parked, cut := r.makeTask("P", "", "backend"), r.makeTask("C", "", "backend")
	r.holds(parked, 1, "archive", run.Parked, run.Owner{})
	r.holds(cut, 2, "archive", run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})

	_, err := r.prepare(asUser, Request{Ref: "P"})
	if pe, ok := errors.AsType[*run.ParkedError](err); !ok || !pe.Held {
		t.Errorf("Prepare of P = %v, want its holder's parked error", err)
	}
	_, err = r.prepare(asUser, Request{Ref: "C"})
	if busy, ok := errors.AsType[*run.BusyError](err); !ok || busy.Holder.Task != "C" {
		t.Errorf("Prepare of C = %v, want busy, with its holder", err)
	}
}

// wisp resume --all asks for each task its plan found: one archived
// since, as by the run that held it, has nothing to run.
func TestPrepareOfATaskToRestoreArchivedSinceRunsNothing(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	r.setArchived(x, true)
	got, err := r.prepare(asUser, Request{Ref: "X", Restore: true})
	if err != nil || !got.NoRun {
		t.Errorf("Prepare = %+v, %v; want nothing to run", got, err)
	}
	if got, err := r.prepare(asUser, Request{Ref: "X"}); err != nil || got.NoRun {
		t.Errorf("wisp resume X = %+v, %v; want it resumed", got, err)
	}
}

// An agent resumes only its own sub tasks (task/resume).
func TestPrepareRefusesAnAgentOutsideItsScope(t *testing.T) {
	r := newRig(t)
	mine := r.makeTask("mine", "", "backend")
	r.makeTask("other", "", "backend")
	agentOf := actor.Actor{Kind: actor.Agent, Task: "mine", TaskID: string(mine.id)}
	if _, err := r.prepare(agentOf, Request{Ref: "other"}); errs.CodeOf(err) != errs.RefusedForAgent {
		t.Errorf("the agent's Prepare of other = %v, want refused", err)
	}
}

// wisp resume --all asks for each task its plan found: one whose session
// runs by its turn, as another wisp resume brought it back meanwhile, has
// nothing to run. wisp resume of it still resumes it, a running session
// included.
func TestPrepareOfATaskToRestoreWhoseSessionRunsByItsTurnRunsNothing(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	label := fmt.Sprintf("wisp-resume-%d-%s", os.Getpid(), t.Name())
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
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "agent", Dir: filepath.Join(r.tasks, "X"), ID: string(x.id)}); err != nil {
		t.Fatal(err)
	}

	got, err := r.prepare(asUser, Request{Ref: "X", Restore: true})
	if err != nil || !got.NoRun {
		t.Errorf("Prepare = %+v, %v; want nothing to run", got, err)
	}
	if got, err := r.prepare(asUser, Request{Ref: "X"}); err != nil || got.NoRun {
		t.Errorf("wisp resume X = %+v, %v; want it resumed", got, err)
	}
}
