package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

func TestRunOfLeavesOutInputAndEnv(t *testing.T) {
	r := run.Run{
		DisplayID: "r1", Workflow: "add", State: run.Running,
		Input:  json.RawMessage(`{"token":"sentinel-secret"}`),
		Env:    []string{"X=sentinel-secret"},
		Caller: actor.Actor{Kind: actor.User},
		Activities: []activity.Row{{
			Seq: 1, Name: "a", State: activity.Done,
			Args: json.RawMessage(`"sentinel-secret"`), Output: json.RawMessage(`"sentinel-secret"`),
		}},
	}
	data, err := json.Marshal(RunOf(r, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sentinel-secret") {
		t.Errorf("RunOf leaks input or env: %s", data)
	}
}

func TestRunOfSaysInterrupted(t *testing.T) {
	r := run.Run{DisplayID: "r1", Workflow: "add", State: run.Running, Owner: run.Owner{PID: 42}}
	if got := RunOf(r, false); got.State != "running" || got.OwnerPID != 42 {
		t.Errorf("RunOf(r, false) = %+v", got)
	}
	if got := RunOf(r, true).State; got != "interrupted" {
		t.Errorf("RunOf(r, true).State = %q, want interrupted", got)
	}
}

// A run's caller names its agent when wisp knew which agent it was.
func TestRunOfCarriesTheCallersAgent(t *testing.T) {
	r := run.Run{DisplayID: "r1", Workflow: "add", State: run.Running,
		Caller: actor.Actor{Kind: actor.Agent, Task: "P", TaskID: "qid::task:p", Pane: "qid::pane:p", AgentID: "qid::agent:a"}}
	want := wire.Caller{Kind: "agent", Task: "P", TaskID: "qid::task:p", Pane: "qid::pane:p", AgentID: "qid::agent:a"}
	if got := RunOf(r, false).Caller; got != want {
		t.Errorf("RunOf's caller = %+v, want %+v", got, want)
	}
	data, err := json.Marshal(wire.Caller{Kind: "user"})
	if err != nil || string(data) != `{"kind":"user"}` {
		t.Errorf("the user's caller = %s, %v; want only its kind", data, err)
	}
}

// An interrupted run says whether it was being undone, which its state
// (interrupted) can't; no other run says so.
func TestRunOfSaysAnInterruptedRunWasUndoing(t *testing.T) {
	undoing := run.Run{DisplayID: "r1", Workflow: "add", State: run.Undoing, Undo: true}
	if !RunOf(undoing, true).Undoing {
		t.Error("an interrupted undoing run doesn't say it was undoing")
	}
	for _, c := range []struct {
		r           run.Run
		interrupted bool
	}{
		{undoing, false},
		{run.Run{State: run.Running}, true},
		{run.Run{State: run.Parked, Undo: true}, false},
	} {
		if RunOf(c.r, c.interrupted).Undoing {
			t.Errorf("RunOf(%s, %v) says it was undoing", c.r.State, c.interrupted)
		}
	}
	data, err := json.Marshal(RunOf(run.Run{State: run.Running}, true))
	if err != nil || strings.Contains(string(data), "undoing") {
		t.Errorf("a run that wasn't undoing = %s, %v; want no undoing field", data, err)
	}
}
