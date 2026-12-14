package migrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
)

// loneRecord records a lone worktree at old/<repo>/<name>, its folder
// made, with no git behind it: enough for the plan.
func (r *rig) loneRecord(repo, name string) made {
	r.t.Helper()
	path := filepath.Join(r.old, repo, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		r.t.Fatal(err)
	}
	return r.record(repo+"/"+name, path, map[string]string{repo: path})
}

// plan is the rig's moves, with statuses giving each task's live agents'
// statuses.
func (r *rig) plan(statuses map[task.ID][]string, names ...string) Moves {
	r.t.Helper()
	m, err := planMoves(context.Background(), r.deps(), names, func(w *task.Worktree) []string { return statuses[w.TaskID] })
	if err != nil {
		r.t.Fatal(err)
	}
	return m
}

func byTask(m Moves) map[string]Step {
	out := map[string]Step{}
	for _, s := range m.Steps {
		out[s.Task] = s
	}
	return out
}

func TestPlanMovesSkipsTasksWithAgentsWorkingOrWaiting(t *testing.T) {
	r := newRig(t)
	working := r.loneRecord("mobile", "busy")
	waiting := r.loneRecord("mobile", "asking")
	quiet := r.loneRecord("mobile", "quiet")

	steps := byTask(r.plan(map[task.ID][]string{
		working.id: {"idle", "working"},
		waiting.id: {"needs_you"},
		quiet.id:   {"done", "idle"},
	}))
	if len(steps) != 3 {
		t.Fatalf("steps = %+v, want one for each of busy, asking and quiet", steps)
	}
	if skip := steps["busy"].Skip; !strings.Contains(skip, "working") {
		t.Errorf("busy's skip = %q, want it skipped for its working agent", skip)
	}
	if skip := steps["asking"].Skip; !strings.Contains(skip, "waiting on you") {
		t.Errorf("asking's skip = %q, want it skipped for its agent waiting on you", skip)
	}
	q := steps["quiet"]
	if want := filepath.Join(r.tasks, "quiet", "mobile"); q.Skip != "" || q.From != quiet.folder || q.To != want || q.OldName != "mobile/quiet" {
		t.Errorf("quiet = %+v, want it to move %s → %s, named mobile/quiet", q, quiet.folder, want)
	}
}

func TestPlanMovesSkipsTwoLoneWorktreesWithOneName(t *testing.T) {
	r := newRig(t)
	r.loneRecord("mobile", "feat")
	r.loneRecord("tools", "feat")
	r.loneRecord("tools", "other")

	m := r.plan(nil)
	want := "two worktrees called feat (in mobile, tools) would become one task: rename one first; rerun with --name mobile/feat=feat-mobile"
	n := 0
	for _, s := range m.Steps {
		switch s.Task {
		case "feat":
			n++
			if s.Skip != want {
				t.Errorf("%s's skip = %q, want %q", s.From, s.Skip, want)
			}
		case "other":
			if s.Skip != "" {
				t.Errorf("other is skipped: %s", s.Skip)
			}
		}
	}
	if n != 2 {
		t.Errorf("steps = %+v, want both feats", m.Steps)
	}
}

// What's already at the destination is never overwritten or merged into.
func TestPlanMovesSkipsADestinationThatsTaken(t *testing.T) {
	r := newRig(t)
	m := r.loneRecord("mobile", "feat")
	taken := filepath.Join(r.tasks, "feat", "mobile")
	if err := os.MkdirAll(taken, 0o755); err != nil {
		t.Fatal(err)
	}
	steps := r.plan(nil).Steps
	if len(steps) != 1 || !strings.Contains(steps[0].Skip, taken+" already exists") {
		t.Fatalf("steps = %+v, want %s skipped because %s exists", steps, m.folder, taken)
	}
}

// --name moves one under another name, and one that names nothing to
// migrate is a warning.
func TestPlanMovesTakesNames(t *testing.T) {
	r := newRig(t)
	r.loneRecord("mobile", "feat")
	m := r.plan(nil, "mobile/feat=feat-b", "nope=x")
	if len(m.Steps) != 1 || m.Steps[0].Task != "feat-b" || !m.Steps[0].Renamed {
		t.Errorf("steps = %+v, want feat moving as feat-b, renamed", m.Steps)
	}
	if want := []string{"wisp: warning: nothing to migrate is called nope; ignoring --name nope=x"}; strings.Join(m.Warnings, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings = %q, want %q", m.Warnings, want)
	}
}

// A task whose migrate run is being undone says so: wisp migrate --yes
// finishes that undo first, as the dry run says (ledger 305).
func TestPlanMovesNamesAnUndoUnderWay(t *testing.T) {
	r := newRig(t)
	m := r.loneRecord("mobile", "feat")
	got := r.start(asUser, m, "feat-b")
	if _, err := r.st.DB.Exec("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE id = ?", string(got.ID)); err != nil {
		t.Fatal(err)
	}
	steps := r.plan(nil).Steps
	if len(steps) != 1 || steps[0].Undoing != got.DisplayID || steps[0].Run != nil || steps[0].Task != "feat" {
		t.Errorf("steps = %+v, want feat, moving under its own name, its undo %s under way", steps, got.DisplayID)
	}
}

// A move that fails leaves no empty task folder behind for a lone
// worktree (ledger 231): the next plan would find it taken.
func TestAFailedMoveLeavesNoEmptyTaskFolder(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")
	parent := filepath.Dir(m.folder)
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	got, err := r.migrate(asUser, m, "feat")
	if err == nil || got.State != run.Failed {
		t.Fatalf("migrate = %v, state %s; want failed: the folder can't move", err, got.State)
	}
	if exists(filepath.Join(r.tasks, "feat")) {
		t.Error("the failed move left the task folder it made")
	}
	if err := os.Chmod(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	r.kept(m)
}

// A run cut short whose stop failed did something a cancel undoes: its
// switches (ledger 259).
func TestUndoableCountsAFailedStop(t *testing.T) {
	in := []byte(`{"task_id":"qid::task:x","name":"feat"}`)
	rows := func(stop activity.State) []activity.Row {
		return []activity.Row{{Seq: 1, Name: "stop", State: stop}, {Seq: 2, Name: "move", State: activity.Pending}}
	}
	for state, want := range map[activity.State]bool{activity.Pending: false, activity.Started: true, activity.Failed: true} {
		if got := undoable(run.Run{Input: in, Activities: rows(state)}); got != want {
			t.Errorf("undoable with stop %s = %v, want %v", state, got, want)
		}
	}
}

// Prepare plans one task's move: a fresh run of its name, or the run cut
// short to resume; a skipped one, or one whose undo is under way, is a
// conflict saying why; an agent is refused.
func TestPrepare(t *testing.T) {
	r := newRig(t)
	feat := r.lone("mobile", "feat")
	busy := r.loneRecord("tools", "busy")
	cut := r.lone("tools", "cut")
	cutRun := r.start(asUser, cut, "cut-b")
	ctx := actor.With(context.Background(), asUser)

	p, err := Prepare(ctx, r.deps(), Request{Task: feat.id, Names: []string{"mobile/feat=feat-b"}})
	if err != nil {
		t.Fatal(err)
	}
	in, _ := p.Begin.Input.(Input)
	if p.Begin.Workflow != Name || p.Begin.LockKey != string(feat.id) || in.Name != "feat-b" || in.TaskID != feat.id || p.Resume != "" || p.InOwnSession {
		t.Errorf("Prepare of feat = %+v, want a fresh run moving it as feat-b", p)
	}

	if p, err := Prepare(ctx, r.deps(), Request{Task: cut.id}); err != nil || p.Resume != cutRun.ID {
		t.Errorf("Prepare of cut = %+v, %v; want its run %s resumed", p, err, cutRun.DisplayID)
	}

	if _, err := r.st.DB.Exec("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1 WHERE id = ?", string(cutRun.ID)); err != nil {
		t.Fatal(err)
	}
	_, err = Prepare(ctx, r.deps(), Request{Task: cut.id})
	if want := "its migrate run " + cutRun.DisplayID + " is being undone"; errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), want) {
		t.Errorf("Prepare of cut while undoing = %v, want a conflict saying %q", err, want)
	}

	if err := os.MkdirAll(filepath.Join(r.tasks, "busy", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(ctx, r.deps(), Request{Task: busy.id}); errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("Prepare of busy = %v, want its skip, a conflict", err)
	}

	agent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, TaskID: string(feat.id)})
	if _, err := Prepare(agent, r.deps(), Request{Task: feat.id}); errs.CodeOf(err) != errs.RefusedForAgent {
		t.Errorf("Prepare as an agent = %v, want refused", err)
	}
}

// A check before a run cut short that did something fails as a
// *CutShortError, for the caller to undo it.
func TestPrepareGivesTheRunCutShortToUndoWhenACheckFails(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")
	got := r.start(asUser, m, "feat")
	r.cutShort(got)
	// git can't follow the move: the repo is gone.
	if err := os.Rename(r.repos["mobile"], r.repos["mobile"]+"-gone"); err != nil {
		t.Fatal(err)
	}
	_, err := Prepare(actor.With(context.Background(), asUser), r.deps(), Request{Task: m.id})
	var cut *CutShortError
	if !errors.As(err, &cut) || cut.Run.ID != got.ID || !strings.Contains(err.Error(), "can't find the mobile repo") {
		t.Errorf("Prepare = %v, want the check's error, with run %s to undo", err, got.DisplayID)
	}
}

// A migrate run under way (Deps.Going: a live process runs it, or wispd
// has it queued) is never one cut short. The plan names it and skips
// nothing, and Prepare follows it: it checks nothing, starts and resumes
// nothing, and undoes nothing, even when a check would fail. The same
// goes for one whose undo is under way.
func TestARunUnderWayIsFollowed(t *testing.T) {
	r := newRig(t)
	m := r.lone("mobile", "feat")
	got := r.start(asUser, m, "feat-b")
	r.cutShort(got) // stop done, move started: a cancel would undo it
	// git can't follow the move: the repo is gone, so ready would fail.
	if err := os.Rename(r.repos["mobile"], r.repos["mobile"]+"-gone"); err != nil {
		t.Fatal(err)
	}
	d := r.deps()
	d.Going = func(x run.Run) bool { return x.ID == got.ID }
	ctx := actor.With(context.Background(), asUser)

	moves, err := PlanMoves(ctx, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := byTask(moves)["feat-b"]
	if !ok || s.Going == nil || s.Going.ID != got.ID || s.Run != nil || s.Skip != "" || s.Finish {
		t.Errorf("steps = %+v, want feat-b moving in run %s, under way, and nothing cut short or skipped", moves.Steps, got.DisplayID)
	}
	for _, state := range []string{"running", "undoing"} {
		if _, err := r.st.DB.Exec("UPDATE workflow_run SET state = ?, undo = ? WHERE id = ?", state, state == "undoing", string(got.ID)); err != nil {
			t.Fatal(err)
		}
		p, err := Prepare(ctx, d, Request{Task: m.id})
		if err != nil || p.Follow != got.ID || p.Resume != "" || p.Begin.Workflow != "" {
			t.Errorf("Prepare while %s = %+v, %v; want run %s followed", state, p, err, got.DisplayID)
		}
	}
	now, err := run.Get(r.st.DB, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a := r.activity(now, "stop"); a.State != activity.Done {
		t.Errorf("stop is %s, want done: nothing undone", a.State)
	}
}
