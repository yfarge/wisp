package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// subTaskOf records the task name, with backend, as a sub task of
// parent, its folder beside parent's in the tasks folder.
func subTaskOf(t *testing.T, st *sqlite.Store, name, parent string) {
	t.Helper()
	p, err := task.FindTask(st, parent)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(filepath.Dir(p.Folder), name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(folder, "backend"), CreatedAt: now.Add(-time.Hour)}
	tasktest.MustAdd(t, st, w, folder)
	if err := os.MkdirAll(w.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE task SET parent_id = ? WHERE id = ?", string(p.ID), string(w.TaskID)); err != nil {
		t.Fatal(err)
	}
}

// resumeAndFollow posts wisp resume ref as c, from env, and watches the
// holder it answers to its end, completed.
func resumeAndFollow(t *testing.T, d daemon, c *client.Client, ref string, env ...string) wire.Started {
	t.Helper()
	var started wire.Started
	if err := post(c, wire.PathResumeTask, resumeOf(ref, env...), &started); err != nil {
		t.Fatalf("resume %s: %v", ref, err)
	}
	if !started.Following || !started.Again {
		t.Errorf("resume %s answered %+v, want its holder to follow, again", ref, started)
	}
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the holder of %s's watch = %+v, want it completed", ref, us)
	}
	return started
}

// The holder a resume finishes runs as its stored caller, whoever asks:
// an agent that may resume the task finishes the user's run as the user.
// One that may not resume the task is refused, and the run stays.
func TestAResumeFinishesTheHolderAsItsStoredCaller(t *testing.T) {
	var who actor.Actor
	var feat, other func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testWho(&who)} }, func(st *sqlite.Store) {
		feat, other = agentOf(t, st, "feat-x", 7), agentOf(t, st, "other", 8)
		subTaskOf(t, st, "sub", "feat-x")
		cutShortOn(t, st, 61, "test/who", "sub", actor.Actor{Kind: actor.User})
	})
	id := qidtest.ID[qid.Run](61)
	err := post(other(d), wire.PathResumeTask, resumeOf("sub"), nil)
	var we *wire.Error
	const refusal = "agents can't resume a task: it restarts every agent in the task; ask the user"
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) || we.Message != refusal {
		t.Errorf("another task's agent's resume = %v, want %q", err, refusal)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id.DisplayID(), &got); err != nil || got.State != "interrupted" {
		t.Fatalf("after the refusal the run is %+v (%v), want it interrupted still", got, err)
	}
	if s := resumeAndFollow(t, d, feat(d), "sub"); s.ID != string(id.Qid()) {
		t.Errorf("the agent's resume follows %s, want run 61", s.DisplayID)
	}
	if who.Kind != actor.User {
		t.Errorf("the holder ran as %+v, want its stored caller, the user", who)
	}
}

// The holder gets the resumer's secret-named variables only when the
// resumer is its stored caller, as wisp workflow resume gives them: an
// agent's own run on its sub task; not the user's run there.
func TestAnAgentsResumeFillsSecretsOnlyForItsOwnRun(t *testing.T) {
	saw := &sawEnv{runs: map[string]string{}}
	var feat func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testEnv(saw)} }, func(st *sqlite.Store) {
		feat = agentOf(t, st, "feat-x", 7)
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		subTaskOf(t, st, "mine", "feat-x")
		subTaskOf(t, st, "users", "feat-x")
		cutShortOn(t, st, 62, "test/env", "mine", actor.Actor{Kind: actor.Agent, Task: "feat-x", TaskID: string(x.ID)})
		cutShortOn(t, st, 63, "test/env", "users", actor.Actor{Kind: actor.User})
	})
	resumeAndFollow(t, d, feat(d), "mine", "X_TOKEN=resumer", "X_PLAIN=resumer")
	resumeAndFollow(t, d, feat(d), "users", "X_TOKEN=resumer", "X_PLAIN=resumer")
	for task, want := range map[string]string{"mine": "token=resumer plain=stored", "users": "token= plain=stored"} {
		if got := saw.of(`"` + task + `"`); got != want {
			t.Errorf("the run on %s saw %q, want %q", task, got, want)
		}
	}
}

// An agent's resume of its own task is refused before its holder is
// touched: the run stays as it is.
func TestAnAgentsResumeOfItsOwnTaskLeavesItsHolder(t *testing.T) {
	var who actor.Actor
	var feat func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testWho(&who)} }, func(st *sqlite.Store) {
		feat = agentOf(t, st, "feat-x", 7)
		cutShortOn(t, st, 64, "test/who", "feat-x", actor.Actor{Kind: actor.User})
	})
	err := post(feat(d), wire.PathResumeTask, resumeOf("feat-x"), nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) {
		t.Errorf("the agent's resume of its own task = %v, want refused", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](64).DisplayID(), &got); err != nil || got.State != "interrupted" {
		t.Errorf("the run is %+v (%v), want it interrupted still", got, err)
	}
}

// A holder of a workflow or version wispd doesn't run, as a newer
// build's after a rollback, is a conflict that says so, and stays.
func TestAResumeMeetingAHolderWispdDoesntRunIsAConflict(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		cutShortOn(t, st, 65, "remove", "feat-x", actor.Actor{Kind: actor.User})
		if _, err := st.DB.Exec("UPDATE workflow_run SET version = 2"); err != nil {
			t.Fatal(err)
		}
	})
	err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf("feat-x"), nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != "wispd doesn't run remove v2" {
		t.Errorf("resume = %v, want the conflict", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](65).DisplayID(), &got); err != nil || got.State != "interrupted" {
		t.Errorf("the run is %+v (%v), want it interrupted still", got, err)
	}
}

// The holder is answered to follow while it runs on: its end waits for
// the answer, and the watch gives it after.
func TestAResumeIsAnsweredBeforeItsHolderEnds(t *testing.T) {
	gate := make(chan struct{})
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testGated(gate)} }, func(st *sqlite.Store) {
		cutShortOn(t, st, 66, "test/gated", "feat-x", actor.Actor{Kind: actor.User})
	})
	id := qidtest.ID[qid.Run](66)
	var started wire.Started
	if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf("feat-x"), &started); err != nil || !started.Following {
		close(gate)
		t.Fatalf("resume = %+v, %v; want its holder followed", started, err)
	}
	// The answer comes once wispd has claimed the holder (it owns it now,
	// in place of the fixture's dead pid 200), which may not have started
	// its gated activity yet: it is pending or started.
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id.DisplayID(), &got); err != nil || !got.EndedAt.IsZero() || got.OwnerPID != os.Getpid() ||
		(got.Activities[0].State != "pending" && got.Activities[0].State != "started") {
		t.Errorf("once the resume answered the holder is %+v (%v), want it claimed by wispd (pid %d) and at one still", got, err, os.Getpid())
	}
	close(gate)
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the watch = %+v, want the holder completed", us)
	}
}

// A holder that ends at once is still followed, never busy.
func TestAResumeOfAHolderThatEndsAtOnceFollowsIt(t *testing.T) {
	names := []string{"feat-x", "other"}
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		for i := range 8 {
			name := fmt.Sprintf("t%d", i)
			subTaskOf(t, st, name, "feat-x")
			cutShortOn(t, st, uint64(70+i), "test/one", name, actor.Actor{Kind: actor.User})
			names = append(names, name)
		}
	})
	for _, name := range names[2:] {
		var started wire.Started
		if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf(name), &started); err != nil || !started.Following || !started.Again {
			t.Fatalf("resume %s = %+v, %v; want its holder followed", name, started, err)
		}
	}
}

// A holder met while it was undone says so (Undoing), for the client
// to go on once the undo ended it; one met going forward doesn't.
func TestAResumeSaysWhetherItsHolderWasUndoing(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		cutShortOn(t, st, 67, "test/one", "other", actor.Actor{Kind: actor.User})
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		r := runAt(68, run.Undoing, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
		r.Workflow, r.TaskID, r.Task, r.Error, r.Undo = "test/one", x.ID.Qid(), "feat-x", "it failed", true
		r.Activities[0].Name, r.Activities[0].Kind, r.Activities[0].State = "one", activity.Checked, activity.Done
		if err := run.Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
	})
	for ref, undoing := range map[string]bool{"other": false, "feat-x": true} {
		var started wire.Started
		if err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf(ref), &started); err != nil || started.Undoing != undoing {
			t.Errorf("resume %s = %+v, %v; want Undoing %v", ref, started, err, undoing)
		}
		d.watch(t, started.ID)
	}
}

// A resume whose checks overran the start's budget starts nothing, its
// holder included: the run cut short stays as it was, for the next
// resume to finish.
func TestAResumeWhoseChecksTakeTooLongLeavesItsHolder(t *testing.T) {
	var who actor.Actor
	d := fixtureWith(t, func(o *wispd.Options) {
		o.Workflows, o.StartWithin = []run.Workflow{testWho(&who)}, time.Nanosecond
	}, func(st *sqlite.Store) {
		cutShortOn(t, st, 69, "test/who", "feat-x", actor.Actor{Kind: actor.User})
	})
	err := post(d.client(d.home, "", ""), wire.PathResumeTask, resumeOf("feat-x"), nil)
	if err == nil || !strings.Contains(err.Error(), "started nothing") {
		t.Errorf("resume = %v, want it to start nothing", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+qidtest.ID[qid.Run](69).DisplayID(), &got); err != nil || got.State != "interrupted" {
		t.Errorf("the holder is %+v (%v), want it interrupted still", got, err)
	}
}

// A task wisp resume --all restores says no config warning: its plan said
// them. So too when the task's holder is finished first.
func TestATaskToRestoreSaysNoConfigWarning(t *testing.T) {
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		cutShortOn(t, st, 80, "test/one", "feat-x", actor.Actor{Kind: actor.User})
	})
	cfg := filepath.Join(d.home, ".config", "wisp", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("bogus = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := resumeOf("feat-x")
	in.Restore = true
	var started wire.Started
	if err := post(d.client(d.home, "", ""), wire.PathResumeTask, in, &started); err != nil {
		t.Fatal(err)
	}
	for _, l := range started.Lines {
		if strings.Contains(l.Text, "bogus") {
			t.Errorf("the restore said %q, want no config warning", l.Text)
		}
	}
	d.watch(t, started.ID)
}
