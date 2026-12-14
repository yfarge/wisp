package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// resumeOf is the request of wisp resume ref, from env.
func resumeOf(ref string, env ...string) wire.ResumeTask {
	return wire.ResumeTask{RunCommand: wire.RunCommand{Env: env}, TaskRef: wire.TaskRef{Ref: ref}}
}

// A resume that meets the run holding its task, cut short, has wispd
// finish that run first, as its stored caller, and answers it to follow,
// saying so (Again): the client follows it, then asks again.
func TestAResumeFinishesTheRunCutShortHoldingItsTask(t *testing.T) {
	var who actor.Actor
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testWho(&who)} }, func(st *sqlite.Store) {
		cutShortOn(t, st, 51, "test/who", "feat-x", actor.Actor{Kind: actor.User})
	})
	id := qidtest.ID[qid.Run](51)
	var started wire.Started
	if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf("feat-x"), &started); err != nil {
		t.Fatal(err)
	}
	line := wire.Line{Text: "wisp: finishing the test/who of feat-x that was cut short (run " + id.DisplayID() + ")", Stream: wire.StreamErr}
	if started.ID != string(id.Qid()) || !started.Following || !started.Again || len(started.Lines) != 1 || started.Lines[0] != line {
		t.Errorf("resume answered %+v, want run 51 to follow, again, saying %q", started, line.Text)
	}
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the holder's watch = %+v, want it completed", us)
	}
	if who.Kind != actor.User {
		t.Errorf("the holder ran as %+v, want its stored caller, the user", who)
	}
}

// A holder cut short while it was being undone is finished first too,
// saying so.
func TestAResumeFinishesAnUndoCutShortFirst(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		r := runAt(52, run.Undoing, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
		r.Workflow, r.TaskID, r.Task, r.Error = "test/one", x.ID.Qid(), "feat-x", "it failed"
		r.Activities[0].Name, r.Activities[0].Kind, r.Activities[0].State = "one", activity.Checked, activity.Done
		if err := run.Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
	})
	id := qidtest.ID[qid.Run](52)
	var started wire.Started
	if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf("feat-x"), &started); err != nil {
		t.Fatal(err)
	}
	want := "wisp: finishing the undo of the test/one of feat-x first (run " + id.DisplayID() + ")"
	if !started.Again || len(started.Lines) != 1 || started.Lines[0].Text != want {
		t.Errorf("resume answered %+v, want %q", started, want)
	}
	d.watch(t, started.ID)
}

// The user's resume of a task whose run an agent started, cut short,
// finishes that run without the user's secrets: the run has its stored
// environment alone, as wisp workflow resume would give it (ownRun).
func TestTheUsersResumeOfAnAgentsRunHasNoSecrets(t *testing.T) {
	saw := &sawEnv{runs: map[string]string{}}
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testEnv(saw)} }, func(st *sqlite.Store) {
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		tasktest.MustMakeTask(t, st, "sub", filepath.Join(t.TempDir(), "sub"), now.Add(-time.Hour), x.ID)
		cutShortOn(t, st, 53, "test/env", "feat-x", actor.Actor{Kind: actor.Agent, Task: "feat-x", TaskID: string(x.ID)})
		cutShortOn(t, st, 54, "test/env", "other", actor.Actor{Kind: actor.User})
	})
	for _, ref := range []string{"feat-x", "other"} {
		var started wire.Started
		if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf(ref, "X_TOKEN=resumer", "X_PLAIN=resumer"), &started); err != nil {
			t.Fatalf("resume %s: %v", ref, err)
		}
		d.watch(t, started.ID)
	}
	for ref, want := range map[string]string{"feat-x": "token= plain=stored", "other": "token=resumer plain=stored"} {
		if got := saw.of(`"` + ref + `"`); got != want {
			t.Errorf("the run on %s saw %q, want %q", ref, got, want)
		}
	}
}

// A resume that meets a parked holder is its parked error, and one a
// live process runs is busy: wispd leaves both.
func TestAResumeOfAHeldTaskIsRefused(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		for n, name := range map[uint64]string{58: "feat-x", 59: "other"} {
			x, err := task.FindTask(st, name)
			if err != nil {
				t.Fatal(err)
			}
			r := parkedOne(n, true, true)
			if name == "other" {
				r.State, r.Owner = run.Running, live
			}
			r.TaskID, r.Task = x.ID.Qid(), name
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	})
	for ref, code := range map[string]errs.Code{"feat-x": errs.Parked, "other": errs.Conflict} {
		err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf(ref), nil)
		if !isCode(err, code) {
			t.Errorf("resume %s = %v, want %s", ref, err, code)
		}
	}
}

// wisp resume --all's plan is the user's: an agent's is refused.
func TestAnAgentsRestorePlanIsRefused(t *testing.T) {
	var feat func(daemon) *client.Client
	d := fixture(t, func(st *sqlite.Store) { feat = agentOf(t, st, "feat-x", 7) })
	err := feat(d).Do(context.Background(), 5*time.Second, "GET", wire.PathRestore, nil, &wire.RestorePlan{})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) {
		t.Errorf("an agent's plan = %v, want refused", err)
	}
	var plan wire.RestorePlan
	if err := d.get(t, d.home, wire.PathRestore, &plan); err != nil || len(plan.Tasks) != 0 {
		t.Errorf("the user's plan = %+v, %v; want nothing to restore", plan, err)
	}
}

// testResult is test/result: one checked activity, one, whose output is
// {"n":2}, and a result that doubles it.
func testResult() run.Workflow {
	return run.Workflow{Name: "test/result", Version: 1,
		Activities: map[string]activity.Def{"one": {
			Kind:  activity.Checked,
			Do:    func(context.Context, activity.Call) (any, error) { return map[string]int{"n": 2}, nil },
			Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
		}},
		Result: func(outputs map[string]json.RawMessage) any {
			var o struct{ N int }
			_ = json.Unmarshal(outputs["one"], &o)
			return map[string]int{"doubled": 2 * o.N}
		},
	}
}

// A completed run of a workflow with a result is read with it; one still
// under way, or of another workflow, has none.
func TestACompletedRunIsReadWithItsResult(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testResult()} }, func(st *sqlite.Store) {
		done := runAt(56, run.Completed, run.Owner{})
		done.Workflow = "test/result"
		done.Activities[0].Name, done.Activities[0].Kind, done.Activities[0].Output = "one", activity.Checked, json.RawMessage(`{"n":2}`)
		other := runAt(57, run.Completed, run.Owner{})
		for _, r := range []run.Run{done, other} {
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	})
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](56).DisplayID(), &got); err != nil || string(got.Result) != `{"doubled":4}` {
		t.Errorf("the run's result = %s (%v), want {\"doubled\":4}", got.Result, err)
	}
	var other wire.Run
	if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](57).DisplayID(), &other); err != nil || other.Result != nil {
		t.Errorf("a remove's result = %s (%v), want none", other.Result, err)
	}
}
