package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// The reads ask wispd's paths. A ref holds a / for one worktree: it goes
// escaped, as one part of the path, and wispd decodes it.
func TestReadsAskTheirPaths(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.RequestURI)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(struct{}{})
	}))
	c := client.New(p.Socket)
	ctx := context.Background()
	if _, _, err := c.Tasks(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"feat-x/backend", ""} {
		if _, err := c.Task(ctx, time.Second, ref); err != nil {
			t.Fatal(err)
		}
	}
	for _, all := range []bool{false, true} {
		if _, err := c.Runs(ctx, time.Second, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Run(ctx, time.Second, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET " + wire.PathTasks,
		"GET " + wire.PathTask + "feat-x%2Fbackend",
		"GET " + wire.PathTask,
		"GET " + wire.PathRuns,
		"GET " + wire.PathRuns + "?all=1",
		"GET " + wire.PathRun + "ab12cd34",
	}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

// A budget of 0 has no cap: the call waits for the reply however long it
// takes, as the picker's first load does.
func TestABudgetOfZeroWaitsForTheReply(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(wire.Tasks{Tasks: []wire.Task{{Name: "feat-x"}}})
	}))
	got, _, err := client.New(p.Socket).Tasks(context.Background(), 0)
	if err != nil || len(got.Tasks) != 1 || got.Tasks[0].Name != "feat-x" {
		t.Errorf("Tasks with no cap = %+v, %v; want feat-x", got, err)
	}
}

// Tasks gives the build of the wispd that answered, from its reply's
// Wisp-Build header, error replies included; "" when none answered.
func TestTasksGivesTheBuildThatAnswered(t *testing.T) {
	fail := false
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, "theirs")
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeInternal, Message: "failed to list tasks"})
			return
		}
		_ = json.NewEncoder(w).Encode(wire.Tasks{})
	}))
	c := client.New(p.Socket, client.WithBuild("mine"))
	if c.Build() != "mine" {
		t.Errorf("Build() = %q, want mine", c.Build())
	}
	if _, build, err := c.Tasks(context.Background(), time.Second); err != nil || build != "theirs" {
		t.Errorf("Tasks gave build %q, %v; want theirs", build, err)
	}
	fail = true
	if _, build, err := c.Tasks(context.Background(), time.Second); err == nil || build != "theirs" {
		t.Errorf("a failed Tasks gave build %q, %v; want theirs and the error", build, err)
	}
	if _, build, err := client.New(clienttest.Paths(t).Socket).Tasks(context.Background(), time.Second); !errors.Is(err, client.ErrDown) || build != "" {
		t.Errorf("Tasks with no wispd gave build %q, %v; want none and ErrDown", build, err)
	}
}
