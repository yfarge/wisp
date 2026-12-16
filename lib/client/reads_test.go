package client_test

import (
	"context"
	"encoding/json"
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
	if _, err := c.Tasks(ctx, time.Second); err != nil {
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
	if _, err := c.Config(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET " + wire.PathTasks,
		"GET " + wire.PathTask + "feat-x%2Fbackend",
		"GET " + wire.PathTask,
		"GET " + wire.PathRuns,
		"GET " + wire.PathRuns + "?all=1",
		"GET " + wire.PathRun + "ab12cd34",
		"GET " + wire.PathConfig,
	}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
}

// A budget of 0 has no cap: the call waits for the reply however long it
// takes.
func TestABudgetOfZeroWaitsForTheReply(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(wire.Tasks{Tasks: []wire.Task{{Name: "feat-x"}}})
	}))
	got, err := client.New(p.Socket).Tasks(context.Background(), 0)
	if err != nil || len(got.Tasks) != 1 || got.Tasks[0].Name != "feat-x" {
		t.Errorf("Tasks with no cap = %+v, %v; want feat-x", got, err)
	}
}

// Config gives wispd's report of config.toml as it sent it.
func TestConfigGivesWispdsReport(t *testing.T) {
	want := wire.ConfigReport{TasksDir: "/t/tasks", Warnings: []string{"wisp: warning: one", "wisp: warning: two"}}
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(want)
	}))
	got, err := client.New(p.Socket).Config(context.Background(), time.Second)
	if err != nil || got.TasksDir != want.TasksDir || !slices.Equal(got.Warnings, want.Warnings) || got.Error != "" {
		t.Errorf("Config = %+v, %v; want %+v", got, err, want)
	}
}
