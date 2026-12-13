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
