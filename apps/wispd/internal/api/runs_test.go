package api_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// testOne is test/one: one checked activity, one, which does nothing and
// whose probe says it didn't happen.
func testOne() run.Workflow {
	return run.Workflow{Name: "test/one", Version: 1, Activities: map[string]activity.Def{"one": {
		Kind:  activity.Checked,
		Do:    func(context.Context, activity.Call) (any, error) { return nil, nil },
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
		Undo:  func(context.Context, activity.Call) error { return nil },
	}}}
}

// parkedOne is a parked test/one run on task n: its activity done when
// done is set, past its pivot when pivot is.
func parkedOne(n uint64, done, pivot bool) run.Run {
	id := qidtest.ID[qid.Run](n)
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "test/one", Version: 1,
		TaskID: qidtest.ID[qid.Task](n).Qid(), Task: "T", Caller: actor.Actor{Kind: actor.User},
		State: run.Parked, Reason: "stopped by Ctrl-C", ParkedSeq: 1, StartedAt: now, UpdatedAt: now,
		Activities: []activity.Row{{Seq: 1, Name: "one", Kind: activity.Checked, State: activity.Pending, Attempts: 0}},
	}
	if done {
		r.Activities[0].State, r.Activities[0].Attempts = activity.Done, 1
	}
	if pivot {
		r.Pivot = 1
	}
	return r
}

// withOne is a fixture whose wispd runs test/one, with runs seeded.
func withOne(t *testing.T, runs ...run.Run) daemon {
	t.Helper()
	return fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		for _, r := range runs {
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// post posts in to path as c, into out.
func post(c *client.Client, path string, in, out any) error {
	return c.Do(context.Background(), 5*time.Second, http.MethodPost, path, in, out)
}

// lastOf is the last state and the end of a watch's updates.
func lastOf(us []wire.RunUpdate) (string, *wire.End) {
	state := ""
	var end *wire.End
	for _, u := range us {
		if u.State != nil {
			state = u.State.State
		}
		if u.End != nil {
			end = u.End
		}
	}
	return state, end
}

// POST /v1/runs/{id}/resume has wispd execute a parked run again, and
// answers with the run to watch.
func TestResumeThroughWispdGivesTheRunToWatch(t *testing.T) {
	d := withOne(t, parkedOne(11, false, false))
	id := qidtest.ID[qid.Run](11)
	var got wire.Started
	if err := post(d.client(d.home, "", ""), wire.RunAction(id.DisplayID(), wire.RunResume), wire.RunCommand{Env: []string{}}, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != string(id.Qid()) || got.DisplayID != id.DisplayID() {
		t.Errorf("Started = %+v, want run 11", got)
	}
	_, _, us := d.watch(t, got.ID)
	if state, end := lastOf(us); state != "completed" || end == nil || end.Error != nil {
		t.Errorf("the resumed run's watch = %+v, want it completed", us)
	}
}

// POST /v1/runs/{id}/cancel of a parked run answers with the run as it
// was, while wispd undoes it, to watch; abandon ends one past its pivot,
// answering with it as it ended.
func TestCancelAndAbandonThroughWispd(t *testing.T) {
	d := withOne(t, parkedOne(12, true, false), parkedOne(13, true, true))
	c := d.client(d.home, "", "")
	cancelled := qidtest.ID[qid.Run](12)
	var was wire.Run
	if err := post(c, wire.RunAction(cancelled.DisplayID(), wire.RunCancel), wire.RunCommand{Env: []string{}}, &was); err != nil {
		t.Fatal(err)
	}
	if was.ID != string(cancelled.Qid()) || was.State != "parked" {
		t.Errorf("cancel's reply = %+v, want run 12 as it was, parked", was)
	}
	// Its end is the cancel's (none) while wispd undoes it, or the
	// cancelled run's once it has.
	_, _, us := d.watch(t, cancelled.DisplayID())
	if state, end := lastOf(us); state != "cancelled" || end == nil {
		t.Errorf("the cancelled run's watch = %+v (last state %q), want it cancelled", us, state)
	}

	abandoned := qidtest.ID[qid.Run](13)
	var got wire.Run
	if err := post(c, wire.RunAction(abandoned.DisplayID(), wire.RunAbandon), nil, &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "failed" || got.Error != "abandoned" {
		t.Errorf("abandon's reply = %+v, want the run failed, abandoned", got)
	}
}

// Each action is checked as its caller: an agent may resume or cancel
// only a run an agent of its own task started, and may never abandon one,
// whatever the run. A run that isn't one is not found; one of a workflow
// wispd doesn't run (the CLI's, until its command moves) is a conflict.
func TestTheRunActionsAreCheckedAsTheCaller(t *testing.T) {
	d := withOne(t, parkedOne(14, true, true))
	id := qidtest.ID[qid.Run](14).DisplayID()
	agent := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(d.home),
		client.WithEnv(func(k string) string {
			if k == actor.EnvAIAgent {
				return "1"
			}
			return ""
		}))
	for _, c := range []struct {
		action, id, code, want string
	}{
		{wire.RunResume, id, string(errs.RefusedForAgent), "agents can't resume that run: another caller started it; ask the user"},
		{wire.RunCancel, id, string(errs.RefusedForAgent), "agents can't cancel that run: another caller started it; ask the user"},
		{wire.RunAbandon, "nope", string(errs.RefusedForAgent), "agents can't abandon a run: it leaves the work half done; ask the user"},
	} {
		err := post(agent, wire.RunAction(c.id, c.action), wire.RunCommand{}, nil)
		var we *wire.Error
		if !errors.As(err, &we) || we.Code != c.code || we.Message != c.want {
			t.Errorf("an agent's %s = %v, want %s %q", c.action, err, c.code, c.want)
		}
	}
	user := d.client(d.home, "", "")
	for _, action := range []string{wire.RunResume, wire.RunCancel, wire.RunAbandon} {
		err := post(user, wire.RunAction("nope", action), wire.RunCommand{}, nil)
		var we *wire.Error
		if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "no workflow run nope" {
			t.Errorf("%s of no run = %v, want not found", action, err)
		}
	}
}

// A run of a workflow this wispd doesn't run is the CLI's: resume is a
// conflict, and the run stays as it is.
func TestResumeOfARunWispdDoesntRunIsAConflict(t *testing.T) {
	d := fixture(t, withParkedAndInterrupted(t))
	id := qidtest.ID[qid.Run](1).DisplayID()
	err := post(d.client(d.home, "", ""), wire.RunAction(id, wire.RunResume), wire.RunCommand{}, nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != "wispd doesn't run remove v2" {
		t.Errorf("resume of a remove run = %v, want the conflict", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id, &got); err != nil || got.State != "parked" {
		t.Errorf("the run is %+v (%v), want it parked still", got, err)
	}
}

// An agent may resume and cancel a run an agent of its own task started,
// through wispd as through the CLI.
func TestAnAgentActsOnItsOwnTasksRun(t *testing.T) {
	agentRun := func(n uint64, taskID string) run.Run {
		r := parkedOne(n, true, false)
		r.Caller = actor.Actor{Kind: actor.Agent, Task: "feat-x", TaskID: taskID}
		return r
	}
	var token string
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		// feat-x's agent, in a pane of its session, known by its token.
		if _, err := st.DB.Exec(`INSERT OR IGNORE INTO session (id, key, tmux_name) VALUES (?, ?, 'feat-x')`, string(x.ID), string(x.ID)); err != nil {
			t.Fatal(err)
		}
		paneID := qidtest.ID[qid.Pane](7)
		if err := pane.Register(st, pane.Pane{ID: paneID, SessionID: x.ID.Qid(), TmuxPane: "%7", Window: "@7"}); err != nil {
			t.Fatal(err)
		}
		id, err := agent.Start(st, paneID, x.ID.Qid(), "claude", agent.SourceStartup, "")
		if err != nil {
			t.Fatal(err)
		}
		tok, hash, err := agentcaller.Issue(string(id), rand.Reader)
		if err == nil {
			err = agent.SetTokenHash(st.DB, id, hash)
		}
		if err != nil {
			t.Fatal(err)
		}
		token = tok
		for _, r := range []run.Run{agentRun(21, string(x.ID)), agentRun(22, string(x.ID))} {
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	})
	env := map[string]string{wire.EnvAgent: token}
	agent := client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(d.home),
		client.WithEnv(func(k string) string { return env[k] }))
	resumed := qidtest.ID[qid.Run](21)
	var got wire.Started
	if err := post(agent, wire.RunAction(resumed.DisplayID(), wire.RunResume), wire.RunCommand{Env: []string{}}, &got); err != nil {
		t.Fatalf("the agent's resume of its own task's run: %v", err)
	}
	if _, _, us := d.watch(t, got.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the resumed run's watch = %+v, want it completed", us)
	}
	cancelled := qidtest.ID[qid.Run](22)
	if err := post(agent, wire.RunAction(cancelled.DisplayID(), wire.RunCancel), wire.RunCommand{Env: []string{}}, nil); err != nil {
		t.Fatalf("the agent's cancel of its own task's run: %v", err)
	}
	if _, _, us := d.watch(t, cancelled.DisplayID()); func() string { s, _ := lastOf(us); return s }() != "cancelled" {
		t.Errorf("the cancelled run's watch = %+v, want it cancelled", us)
	}
}
