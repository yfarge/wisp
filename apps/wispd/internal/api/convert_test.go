package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// fill sets every field of v to a distinct non-zero value, rows included.
func fill(t *testing.T, v reflect.Value, n *int) {
	t.Helper()
	*n++
	switch v.Kind() {
	case reflect.String:
		v.SetString("s" + string(rune('a'+*n%26)) + string(rune('0'+*n%10)) + strings.Repeat("x", *n%3))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Date(2026, 1, 1, 0, 0, *n, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			fill(t, v.Field(i), n)
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := range 2 {
			fill(t, s.Index(i), n)
		}
		v.Set(s)
	default:
		t.Fatalf("fill: unhandled kind %s", v.Kind())
	}
}

func filledItem(t *testing.T) view.Item {
	var it view.Item
	n := 0
	fill(t, reflect.ValueOf(&it).Elem(), &n)
	return it
}

func TestWireTaskMatchesViewItem(t *testing.T) {
	it := filledItem(t)
	got, err := json.Marshal(TaskOf(it))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("wire.Task JSON differs from view.Item's:\n got %s\nwant %s", got, want)
	}
}

func TestEmptyItemKeepsItsNullsAndZeroTimes(t *testing.T) {
	var it view.Item
	got, _ := json.Marshal(TaskOf(it))
	want, _ := json.Marshal(it)
	if string(got) != string(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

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
