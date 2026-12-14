package runner

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/actor"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// A Release is never lost: however many signals wait for the engine, it
// reaches the engine after them.
func TestAReleaseIsNeverDropped(t *testing.T) {
	x := newExecution()
	defer close(x.done)
	go x.forward()
	for range 100 { // far more than wait: the rest are dropped
		x.signal(run.Cancel)
	}
	x.release()
	x.release() // twice is once
	timeout := time.After(5 * time.Second)
	for {
		select {
		case s := <-x.sig:
			if s == run.Release {
				return
			}
		case <-timeout:
			t.Fatal("the Release never reached the engine")
		}
	}
}

// A watch polling a run no execution here holds switches to the
// execution's updates once one here takes the run over (a resume).
func TestAPolledWatchFollowsAnExecutionThatTakesTheRunOver(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	other := run.Owner{PID: 5353, Started: "Sun Dec 13 08:00:00 2026"}
	step := activity.Def{Kind: activity.Checked,
		Do:    func(context.Context, activity.Call) (any, error) { return nil, nil },
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil }}
	w := run.Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{"one": step}}
	theirs := run.New(st, run.NewRegistry(w), run.Options{Self: other, Alive: func(run.Owner) (bool, error) { return true, nil }})
	key := qidtest.ID[qid.Task](1)
	started, err := theirs.Start(actor.With(context.Background(), actor.Actor{Kind: actor.User}), run.Begin{
		Workflow: "test/steps", Plan: run.Plan{Steps: []run.Step{{Name: "one"}}}, LockKey: string(key), TaskID: key.Qid(), Task: "feat-1"})
	if err != nil {
		t.Fatal(err)
	}
	r := New(Deps{Store: st, Self: run.Owner{PID: 4242, Started: "x"}, PollEvery: 10 * time.Millisecond,
		Alive:     func(run.Owner) (bool, error) { return true, nil },
		Workflows: func(compose.Config) *run.Registry { return run.NewRegistry(w) }})
	ch, err := r.Watch(context.Background(), started.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u := <-ch; u.State == nil || u.State.State != "running" {
		t.Fatalf("first update = %+v, want the run's state", u)
	}
	x := newExecution()
	x.b.add(wire.RunUpdate{Line: "wisp: resuming", Stream: wire.StreamErr})
	x.b.add(wire.RunUpdate{End: &wire.End{}})
	x.b.close()
	r.mu.Lock()
	r.live[started.ID] = x
	r.mu.Unlock()
	var got []wire.RunUpdate
	timeout := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case u, ok := <-ch:
			if !ok {
				done = true
				break
			}
			got = append(got, u)
		case <-timeout:
			t.Fatalf("the watch never ended; it had %+v", got)
		}
	}
	if len(got) < 2 || got[len(got)-2].Line != "wisp: resuming" || got[len(got)-1].End == nil {
		t.Errorf("updates after the takeover = %+v, want the execution's line and end", got)
	}
}
