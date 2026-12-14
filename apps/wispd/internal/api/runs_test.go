package api_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/apps/wispd"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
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
// wispd doesn't run (a newer build's) is a conflict.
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

// A run of a workflow this wispd doesn't run, as a newer build's left
// once the older one is installed again, is a conflict to resume, and
// stays as it is.
func TestResumeOfARunWispdDoesntRunIsAConflict(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		newer := runAt(1, run.Parked, run.Owner{})
		newer.Version = 2
		if err := run.Insert(st.DB, newer); err != nil {
			t.Fatal(err)
		}
	})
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

// testWho is test/who: one checked activity, one, which records who ran
// it in *who.
func testWho(who *actor.Actor) run.Workflow {
	return run.Workflow{Name: "test/who", Version: 1, Activities: map[string]activity.Def{"one": {
		Kind: activity.Checked,
		Do: func(ctx context.Context, _ activity.Call) (any, error) {
			*who, _ = actor.From(ctx)
			return nil, nil
		},
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
	}}}
}

// agentOf is a client as the agent of task name, known by its token, in
// pane %n of the task's session; seed registers it.
func agentOf(t *testing.T, st *sqlite.Store, name string, n uint64) func(d daemon) *client.Client {
	t.Helper()
	x, err := task.FindTask(st, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT OR IGNORE INTO session (id, key, tmux_name) VALUES (?, ?, ?)`, string(x.ID), string(x.ID), name); err != nil {
		t.Fatal(err)
	}
	paneID := qidtest.ID[qid.Pane](n)
	if err := pane.Register(st, pane.Pane{ID: paneID, SessionID: x.ID.Qid(), TmuxPane: fmt.Sprintf("%%%d", n), Window: fmt.Sprintf("@%d", n)}); err != nil {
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
	return func(d daemon) *client.Client {
		return client.New(d.paths.Socket, client.WithBuild(build), client.WithCwd(d.home),
			client.WithEnv(func(k string) string {
				if k == wire.EnvAgent {
					return tok
				}
				return ""
			}))
	}
}

// POST /v1/runs/{id}/meet is wisp resume meeting the run that holds the
// task it resumes, cut short (F14): wispd resumes it as its stored
// caller, as a start resumes its task's holder, whoever asks, and answers
// it as a run to follow. An agent that may resume the task may ask,
// though the user started the run; one that may not resume it is
// refused, and the run stays as it is.
func TestMeetResumesAnInterruptedRunAsItsCaller(t *testing.T) {
	var who actor.Actor
	id := qidtest.ID[qid.Run](31)
	var feat, other func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testWho(&who)} }, func(st *sqlite.Store) {
		feat, other = agentOf(t, st, "feat-x", 7), agentOf(t, st, "other", 8)
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		sub := tasktest.MustMakeTask(t, st, "sub", filepath.Join(t.TempDir(), "sub"), now.Add(-time.Hour), x.ID)
		r := runAt(31, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"}) // cut short
		r.Workflow, r.TaskID, r.Task = "test/who", sub.Qid(), "sub"
		r.Activities[0].Name, r.Activities[0].Kind, r.Activities[0].State = "one", activity.Checked, activity.Pending
		if err := run.Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
	})

	err := post(other(d), wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{Env: []string{}}, nil)
	var we *wire.Error
	const refusal = "agents can't resume a task: it restarts every agent in the task; ask the user"
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) || we.Message != refusal {
		t.Errorf("another task's agent's meet = %v, want %q", err, refusal)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id.DisplayID(), &got); err != nil || got.State != "interrupted" {
		t.Fatalf("after the refusal the run is %+v (%v), want it interrupted still", got, err)
	}

	var started wire.Started
	if err := post(feat(d), wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{Env: []string{}}, &started); err != nil {
		t.Fatalf("the meet of feat-x's agent, whose sub task it is: %v", err)
	}
	if started.ID != string(id.Qid()) || started.DisplayID != id.DisplayID() || !started.Following {
		t.Errorf("meet answered %+v, want run 31 to follow", started)
	}
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the met run's watch = %+v, want it completed", us)
	}
	if who.Kind != actor.User {
		t.Errorf("the met run ran as %+v, want its stored caller, the user", who)
	}
}

// A meet of a run a live process runs is that process's: busy, and
// wispd leaves it.
func TestMeetOfARunAnotherProcessRunsIsBusy(t *testing.T) {
	d := fixture(t, withParkedAndInterrupted(t))
	id := qidtest.ID[qid.Run](3)
	err := post(d.client(d.home, "", ""), wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{}, nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || !strings.Contains(we.Message, "is busy") {
		t.Errorf("meet of a live run = %v, want busy", err)
	}
}

// sawEnv is what test/env saw, by task: the run's X_TOKEN, a secret's
// name, and X_PLAIN, which a run stores.
type sawEnv struct {
	mu   sync.Mutex
	runs map[string]string
}

func (s *sawEnv) of(task string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[task]
}

// testEnv is test/env: one checked activity, one, which records the
// X_TOKEN and X_PLAIN it runs with, by its Args (the run's task, as
// cutShortOn stores it), in saw.
func testEnv(saw *sawEnv) run.Workflow {
	return run.Workflow{Name: "test/env", Version: 1, Activities: map[string]activity.Def{"one": {
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			saw.mu.Lock()
			defer saw.mu.Unlock()
			saw.runs[string(c.Args)] = "token=" + stdio.Getenv(ctx, "X_TOKEN") + " plain=" + stdio.Getenv(ctx, "X_PLAIN")
			return nil, nil
		},
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
	}}}
}

// cutShortOn stores run n of workflow, cut short at its one activity, on
// the task named, started by by, with X_PLAIN=stored as its environment.
func cutShortOn(t *testing.T, st *sqlite.Store, n uint64, workflow, name string, by actor.Actor) {
	t.Helper()
	x, err := task.FindTask(st, name)
	if err != nil {
		t.Fatal(err)
	}
	r := runAt(n, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
	r.Workflow, r.TaskID, r.Task, r.Caller, r.Env = workflow, x.ID.Qid(), name, by, []string{"X_PLAIN=stored"}
	r.Activities[0].Name, r.Activities[0].Kind, r.Activities[0].State = "one", activity.Checked, activity.Pending
	r.Activities[0].Args = []byte(`"` + name + `"`)
	if err := run.Insert(st.DB, r); err != nil {
		t.Fatal(err)
	}
}

// meetAndWatch posts the meet of run n as c, and watches it to its end.
func meetAndWatch(t *testing.T, d daemon, c *client.Client, n uint64) {
	t.Helper()
	id := qidtest.ID[qid.Run](n)
	var started wire.Started
	if err := post(c, wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{Env: []string{"X_TOKEN=meeter", "X_PLAIN=meeter"}}, &started); err != nil {
		t.Fatalf("meet of run %d: %v", n, err)
	}
	if !started.Following || started.ID != string(id.Qid()) {
		t.Errorf("meet of run %d answered %+v, want it to follow", n, started)
	}
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("run %d's watch = %+v, want it completed", n, us)
	}
}

// A meet fills the meeter's secret-named variables only when the meeter
// is the run's stored caller, as wisp workflow resume does: the user's
// own run, or an agent's of its own task. Another caller's meet runs the
// run with its stored environment alone. Neither takes the meeter's
// other variables.
func TestMeetFillsSecretsOnlyForTheRunsOwnCaller(t *testing.T) {
	saw := &sawEnv{runs: map[string]string{}}
	var feat func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testEnv(saw)} }, func(st *sqlite.Store) {
		feat = agentOf(t, st, "feat-x", 7)
		x, err := task.FindTask(st, "feat-x")
		if err != nil {
			t.Fatal(err)
		}
		tasktest.MustMakeTask(t, st, "mine", filepath.Join(t.TempDir(), "mine"), now.Add(-time.Hour), x.ID)
		tasktest.MustMakeTask(t, st, "users", filepath.Join(t.TempDir(), "users"), now.Add(-time.Hour), x.ID)
		cutShortOn(t, st, 41, "test/env", "feat-x", actor.Actor{Kind: actor.User})
		cutShortOn(t, st, 42, "test/env", "mine", actor.Actor{Kind: actor.Agent, Task: "feat-x", TaskID: string(x.ID)})
		cutShortOn(t, st, 43, "test/env", "users", actor.Actor{Kind: actor.User})
	})
	meetAndWatch(t, d, d.client(d.home, "", ""), 41) // the user's own run
	meetAndWatch(t, d, feat(d), 42)                  // the agent's own run, on its sub task
	meetAndWatch(t, d, feat(d), 43)                  // the user's run, on the agent's sub task
	for task, want := range map[string]string{
		"feat-x": "token=meeter plain=stored",
		"mine":   "token=meeter plain=stored",
		"users":  "token= plain=stored",
	} {
		if got := saw.of(`"` + task + `"`); got != want {
			t.Errorf("the run on %s saw %q, want %q", task, got, want)
		}
	}
}

// A run that ends as soon as wispd claims it is still followed: the meet
// answers Following, never busy, however soon the run ends after wispd's
// execution claims it. Each run here ends at once.
func TestAMeetOfARunThatEndsAtOnceIsFollowed(t *testing.T) {
	const runs = 40
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testOne()} }, func(st *sqlite.Store) {
		for n := uint64(100); n < 100+runs; n++ {
			r := runAt(n, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
			r.Workflow = "test/one"
			r.Activities[0].Name, r.Activities[0].Kind, r.Activities[0].State = "one", activity.Checked, activity.Pending
			if err := run.Insert(st.DB, r); err != nil {
				t.Fatal(err)
			}
		}
	})
	for n := uint64(100); n < 100+runs; n++ {
		id := qidtest.ID[qid.Run](n)
		var started wire.Started
		err := post(d.client(d.home, "", ""), wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{}, &started)
		if err != nil || !started.Following {
			t.Fatalf("meet of run %d = %+v, %v; want it followed", n, started, err)
		}
	}
}

// A meet of a parked run is its ParkedError, held: wisp resume says the
// task is held by a parked run, and wispd leaves it.
func TestMeetOfAParkedRunIsItsParkedError(t *testing.T) {
	d := withOne(t, parkedOne(14, true, true))
	id := qidtest.ID[qid.Run](14).DisplayID()
	err := post(d.client(d.home, "", ""), wire.RunAction(id, wire.RunMeet), wire.RunCommand{}, nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Parked) {
		t.Errorf("meet of a parked run = %v, want its parked error", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id, &got); err != nil || got.State != "parked" {
		t.Errorf("the run is %+v (%v), want it parked still", got, err)
	}
}

// An agent may meet a run only on one of its sub tasks, as it may resume
// only those (task/resume): a run on its own task is refused, and stays.
func TestAnAgentsMeetOfARunOnItsOwnTaskIsRefused(t *testing.T) {
	var who actor.Actor
	var feat func(daemon) *client.Client
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testWho(&who)} }, func(st *sqlite.Store) {
		feat = agentOf(t, st, "feat-x", 7)
		cutShortOn(t, st, 44, "test/who", "feat-x", actor.Actor{Kind: actor.User})
	})
	id := qidtest.ID[qid.Run](44).DisplayID()
	err := post(feat(d), wire.RunAction(id, wire.RunMeet), wire.RunCommand{}, nil)
	var we *wire.Error
	const refusal = "agents can't resume a task: it restarts every agent in the task; ask the user"
	if !errors.As(err, &we) || we.Code != string(errs.RefusedForAgent) || we.Message != refusal {
		t.Errorf("the agent's meet of a run on its own task = %v, want %q", err, refusal)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id, &got); err != nil || got.State != "interrupted" {
		t.Errorf("the run is %+v (%v), want it interrupted still", got, err)
	}
}

// A meet of a run of a workflow or version wispd doesn't run, as a newer
// build's after a rollback, says so, and wispd leaves it.
func TestMeetOfARunWispdDoesntRunIsAConflict(t *testing.T) {
	d := fixture(t, func(st *sqlite.Store) {
		newer := runAt(1, run.Running, run.Owner{PID: 200, Started: "Sat Dec 12 08:00:00 2026"})
		newer.Version = 2
		if err := run.Insert(st.DB, newer); err != nil {
			t.Fatal(err)
		}
	})
	id := qidtest.ID[qid.Run](1).DisplayID()
	err := post(d.client(d.home, "", ""), wire.RunAction(id, wire.RunMeet), wire.RunCommand{}, nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != string(errs.Conflict) || we.Message != "wispd doesn't run remove v2" {
		t.Errorf("meet of a remove v2 run = %v, want the conflict", err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id, &got); err != nil || got.State != "interrupted" {
		t.Errorf("the run is %+v (%v), want it interrupted still", got, err)
	}
}

// testGated is test/gated: one checked activity, one, which ends only
// once gate is closed.
func testGated(gate chan struct{}) run.Workflow {
	return run.Workflow{Name: "test/gated", Version: 1, Activities: map[string]activity.Def{"one": {
		Kind:  activity.Checked,
		Do:    func(context.Context, activity.Call) (any, error) { <-gate; return nil, nil },
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
	}}}
}

// A run the meet resumed is followed while it runs on: the run's end is
// held until the meet has answered, and the watch then gives it.
func TestAMeetIsAnsweredBeforeTheRunEnds(t *testing.T) {
	gate := make(chan struct{})
	d := fixtureWith(t, func(o *wispd.Options) { o.Workflows = []run.Workflow{testGated(gate)} }, func(st *sqlite.Store) {
		cutShortOn(t, st, 45, "test/gated", "feat-x", actor.Actor{Kind: actor.User})
	})
	id := qidtest.ID[qid.Run](45)
	var started wire.Started
	if err := post(d.client(d.home, "", ""), wire.RunAction(id.DisplayID(), wire.RunMeet), wire.RunCommand{}, &started); err != nil || !started.Following {
		close(gate)
		t.Fatalf("meet = %+v, %v; want it followed", started, err)
	}
	var got wire.Run
	if err := d.get(t, d.home, wire.PathRun+id.DisplayID(), &got); err != nil || !got.EndedAt.IsZero() || got.Activities[0].State != "started" {
		t.Errorf("once the meet answered the run is %+v (%v), want it at one still", got, err)
	}
	close(gate)
	if _, _, us := d.watch(t, started.ID); func() string { s, _ := lastOf(us); return s }() != "completed" {
		t.Errorf("the watch = %+v, want the run completed", us)
	}
}
