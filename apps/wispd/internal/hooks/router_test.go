package hooks

import (
	"context"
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

// routerTask adds task ENG-1 with a backend worktree, and gives the
// worktree's folder: a router call made there is ENG-1's.
func (f *fixture) routerTask() string {
	f.t.Helper()
	folder := filepath.Join(f.t.TempDir(), "ENG-1")
	w := tasktest.MustAdd(f.t, f.st, &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/backend", RepoName: "backend",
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
	if e.Task != "ENG-1" || e.Repo != "backend" || !reflect.DeepEqual(e.Detail, want) || !e.At.Equal(at(10)) {
		t.Errorf("the event = %+v, want %v in ENG-1 at %v", e, want, at(10))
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
	if e := got[0]; e.Task != "ENG-1" || e.Detail["event"] != "PostToolUse" || e.Detail["error"] != "panic: boom" || e.Actor.Kind != actor.Agent {
		t.Errorf("the crash's event = %+v, want ENG-1's PostToolUse, by an agent", e)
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
		if e.Source != (log.Source{Kind: actor.Agent}) || e.Task != "ENG-1" {
			t.Errorf("the event = %+v, want ENG-1's, by an agent", e)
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

// marks counts the unsure marks (turn.Unsure) each agent holds, by agent.
func (f *fixture) marks() map[string]int {
	f.t.Helper()
	rows, err := f.st.DB.Query(`SELECT agent_id, COUNT(*) FROM tool_call WHERE session_id = '' GROUP BY agent_id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			f.t.Fatal(err)
		}
		got[id] = n
	}
	return got
}

// A spooled PreToolUse wispd can't tie to an agent, as one whose pane it
// can't be sure of (it names none, or its pane's tag changed), marks every
// open agent unsure: the call may be any agent's, and it ran unrecorded
// (N1). One from another tmux server is no agent's here, and marks none.
func TestASpooledPreToolUseWispdCantTieToAnAgentMarksEveryAgentUnsure(t *testing.T) {
	call := map[string]any{"tool_name": "Bash", "tool_use_id": "U", "session_id": "S", "cwd": "/x"}
	for _, c := range []struct {
		name  string
		env   func(f *fixture) wire.HookEnvelope
		marks int
	}{
		{"no pane", func(f *fixture) wire.HookEnvelope { return f.routerEnv("", "PreToolUse", call) }, 1},
		{"a pane retagged", func(f *fixture) wire.HookEnvelope {
			e := f.routerEnv("%1", "PreToolUse", call)
			e.WsPane = "qid::pane:another"
			return e
		}, 1},
		{"another tmux server", func(f *fixture) wire.HookEnvelope {
			e := f.routerEnv("%1", "PreToolUse", call)
			e.TmuxSocket = "/tmp/tmux-501/other"
			return e
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.hook("%1", "SessionStart", at(1), nil)
			open := f.open("%1")
			f.replay(c.env(f))
			if got := f.marks()[string(open)]; got != c.marks {
				t.Errorf("the agent's unsure marks = %d, want %d", got, c.marks)
			}
		})
	}
}

// A router failure on a PreToolUse that names no agent marks every open
// agent unsure (N1); a PostToolUse's marks none: its call, if heard, is
// in flight until its turn's Stop.
func TestARouterFailureWithNoAgentMarksEveryAgentUnsure(t *testing.T) {
	f := newFixture(t)
	f.hook("%1", "SessionStart", at(1), nil)
	open := f.open("%1")
	f.post(f.routerEnv("", wire.EventRouterError, wire.RouterFailed{Event: "PostToolUse", Error: "wispd failed"}), Request{})
	if got := f.marks()[string(open)]; got != 0 {
		t.Errorf("after a PostToolUse failure, the agent's unsure marks = %d, want 0", got)
	}
	f.post(f.routerEnv("", wire.EventRouterError, wire.RouterFailed{Event: "PreToolUse", Error: "wispd failed"}), Request{})
	if got := f.marks()[string(open)]; got != 1 {
		t.Errorf("after a PreToolUse failure, the agent's unsure marks = %d, want 1", got)
	}
}

// A posted call from a pane wispd can't read fails, and marks every open
// agent unsure first: its call runs unrecorded, whoever's it is (N1).
func TestARouterCallFromAPaneWispdCantReadMarksEveryAgentUnsure(t *testing.T) {
	f := newFixture(t)
	f.hook("%1", "SessionStart", at(1), nil)
	open := f.open("%1")
	in := json.RawMessage(`{"tool_name": "Bash", "tool_use_id": "U", "session_id": "S", "cwd": "/x"}`)
	if err := f.d.RouterCall(context.Background(), "PreToolUse", in, "%9", tmuxSocket); err == nil {
		t.Error("a call from a pane wispd can't read was recorded")
	}
	if got := f.marks()[string(open)]; got != 1 {
		t.Errorf("the agent's unsure marks = %d, want 1", got)
	}
}
