package hooks

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/wire"
)

// routerTask adds task cache-tab with a backend worktree, and gives the
// worktree's folder: a router call made there is cache-tab's.
func (f *fixture) routerTask() string {
	f.t.Helper()
	folder := filepath.Join(f.t.TempDir(), "cache-tab")
	w := tasktest.MustAdd(f.t, f.st, &task.Worktree{Name: "cache-tab", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: base}, folder)
	return w.Path
}

// routerEnv is an envelope of the router's, from tmux pane target ("" for
// none), run at when.
func (f *fixture) routerEnv(target, event string, payload any) wire.HookEnvelope {
	f.t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	e, err := wire.NewEnvelope(wire.HarnessRouter, event, data, at(10))
	if err != nil {
		f.t.Fatal(err)
	}
	if target != "" {
		e.Pane, e.TmuxSocket = target, tmuxSocket
		f.mu.Lock()
		e.WsPane = f.panes[target].WsPane
		f.mu.Unlock()
	}
	return e
}

func (f *fixture) logged(kind string) []log.Event {
	f.t.Helper()
	got, err := log.Find(f.st.DB, kind, "", "", "")
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

// A block the router posts is recorded as hook_blocked, one event for each
// repo's refusal, in the task whose folder holds the call, as of when the
// router ran, by the agent open in the router's pane.
func TestARoutersBlockIsRecordedByThePanesAgent(t *testing.T) {
	f := newFixture(t)
	backend := f.routerTask()
	f.hook("%1", "SessionStart", at(1), nil)
	open := f.open("%1")
	if open == "" {
		t.Fatal("no agent opened in %1")
	}
	f.post(f.routerEnv("%1", wire.EventRouterBlocked, wire.RouterBlocked{Event: "PreToolUse", Tool: "Bash", Cwd: backend,
		Blocks: []wire.RouterBlock{{Repo: "backend", Hook: "permissions.deny: Bash(rm *)", Target: "rm -rf x"}}}), Request{})

	got := f.logged(log.HookBlocked)
	if len(got) != 1 {
		t.Fatalf("hook_blocked events = %+v, want 1", got)
	}
	e := got[0]
	want := map[string]any{"event": "PreToolUse", "tool": "Bash", "hook": "permissions.deny: Bash(rm *)", "repo": "backend", "target": "rm -rf x"}
	if e.Task != "cache-tab" || e.Repo != "backend" || !reflect.DeepEqual(e.Detail, want) || !e.At.Equal(at(10)) {
		t.Errorf("the event = %+v, want %v in cache-tab at %v", e, want, at(10))
	}
	wantBy := log.Source{Kind: actor.Agent, Task: "feat", TaskID: string(featID), Pane: string(featPane), AgentID: string(open)}
	if e.Source != wantBy {
		t.Errorf("by %+v, want %+v", e.Source, wantBy)
	}
}

// The router's own failure is recorded as router_error: in the call's
// task when its folder names one, else in none.
func TestARoutersErrorIsRecorded(t *testing.T) {
	f := newFixture(t)
	backend := f.routerTask()
	f.post(f.routerEnv("%1", wire.EventRouterError, wire.RouterFailed{Event: "PreToolUse", Error: "the call isn't JSON"}), Request{})
	f.replay(f.routerEnv("%1", wire.EventRouterError, wire.RouterFailed{Event: "PostToolUse", Error: "panic: boom", Cwd: backend}))

	got := f.logged(log.RouterError)
	if len(got) != 2 {
		t.Fatalf("router_error events = %+v, want 2", got)
	}
	// Newest first.
	if e := got[0]; e.Task != "cache-tab" || e.Detail["event"] != "PostToolUse" || e.Detail["error"] != "panic: boom" || e.Actor.Kind != actor.Agent {
		t.Errorf("the crash's event = %+v, want cache-tab's PostToolUse, by an agent", e)
	}
	if e := got[1]; e.Task != "" || !reflect.DeepEqual(e.Detail, map[string]any{"event": "PreToolUse", "error": "the call isn't JSON"}) {
		t.Errorf("the bad input's event = %+v, want no task", e)
	}
}

// A router envelope from outside tmux, or from a pane wispd can't be sure
// is the one it ran in, is still recorded, by an agent it can't name.
func TestARouterEnvelopeWithNoPaneIsRecordedByAnAgent(t *testing.T) {
	f := newFixture(t)
	backend := f.routerTask()
	blocked := wire.RouterBlocked{Event: "PreToolUse", Tool: "Edit", Cwd: backend, Blocks: []wire.RouterBlock{{Repo: "backend", Hook: "guard", Target: "a"}}}
	f.post(f.routerEnv("", wire.EventRouterBlocked, blocked), Request{})
	moved := f.routerEnv("%1", wire.EventRouterBlocked, blocked)
	moved.WsPane = "qid::pane:another"
	f.replay(moved)

	got := f.logged(log.HookBlocked)
	if len(got) != 2 {
		t.Fatalf("hook_blocked events = %+v, want 2", got)
	}
	for _, e := range got {
		if e.Source != (log.Source{Kind: actor.Agent}) || e.Task != "cache-tab" {
			t.Errorf("the event = %+v, want cache-tab's, by an agent", e)
		}
	}
}

// A spooled PostToolUse records nothing yet: it is applied, once.
func TestASpooledPostToolUseRecordsNothing(t *testing.T) {
	f := newFixture(t)
	e := f.routerEnv("%1", "PostToolUse", map[string]any{"tool_name": "Bash", "tool_use_id": "U", "session_id": "S", "cwd": "/x"})
	f.replay(e)
	if got, err := log.Find(f.st.DB, "", "", "", ""); err != nil || len(got) != 0 {
		t.Errorf("events = %+v, %v; want none", got, err)
	}
	if done, err := turn.Applied(f.st.DB, e.ID); err != nil || !done {
		t.Errorf("Applied = %v, %v; want the id claimed", done, err)
	}
}
