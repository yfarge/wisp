package command

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// isAgent reports whether this wisp runs under an agent: Claude Code sets
// CLAUDECODE=1 in the commands it runs.
func isAgent() bool { return os.Getenv("CLAUDECODE") == "1" }

// refuseAgent is the refusal of a command an agent may not run on this
// target, as a *policycheck.Refusal, or nil: it's the user's call. The
// policy file says which resource/action pairs that covers, and f says
// what the target is, for the rules that ask whether it's in the agent's
// scope. Call it once the target is resolved.
func refuseAgent(by actor.Actor, resource, action string, f policycheck.Facts) error {
	return policycheck.Check(by, resource, action, f)
}

// caller is who runs this command by kind alone, with no task or scope:
// enough for a rule that always refuses, before the store is open.
func caller() actor.Actor {
	if isAgent() {
		return actor.Actor{Kind: actor.Agent}
	}
	return actor.Actor{Kind: actor.User}
}

// currentActor is who is running this command: the user or an agent, and
// the task and pane it runs from when that's a pane in a wisp session.
// The task is the one the pane's session is tagged with, so a pane wisp
// never tagged still has its task; a tag whose task is gone gives none, so
// that agent's new task has no parent.
//
// For the user the pane is $TMUX_PANE, where the command was typed. An
// agent's pane is the one its own process runs under, never $TMUX_PANE,
// which it can set: its task decides its scope, what it may act on. The
// scope is that task, its sub tasks and their worktrees; an agent with no
// pane, or whose pane's session names no task, has an empty one. An
// agent's actor is read once per process, so once per command, however
// often the command opens the store.
func currentActor(st *sqlite.Store) actor.Actor {
	if !isAgent() {
		a := actor.Actor{Kind: actor.User}
		tp := os.Getenv("TMUX_PANE")
		if tp == "" {
			return a
		}
		wsPane, wsSession := wsTagsOf(tp)
		a, _ = inPane(st, a, tp, wsPane, wsSession)
		return a
	}
	if agentRead == nil {
		a := agentActor(st)
		agentRead = &a
	}
	return *agentRead
}

// agentRead is this process's agent actor, once read.
var agentRead *actor.Actor

// forgetAgentActor drops the agent actor read so far; tests call it.
func forgetAgentActor() { agentRead = nil }

// agentActor reads an agent's actor: its pane from its processes, then its
// task and scope.
func agentActor(st *sqlite.Store) actor.Actor {
	a := actor.Actor{Kind: actor.Agent}
	panes, err := listPanes()
	if err != nil {
		if !errors.Is(err, tmux.ErrNoServer) {
			logErr("reading the acting pane", err) // the agent has no pane, task or scope
		}
		return a
	}
	parents, err := readProcessParents()
	if err != nil {
		logErr("reading this process's parents", err) // the agent has no pane, task or scope
		return a
	}
	p, ok := actingPane(os.Getpid(), parents, panes)
	if !ok {
		return a
	}
	a, taskID := inPane(st, a, p.ID, p.WsPane, p.WsSession)
	if taskID == "" {
		return a
	}
	scope, err := subtasks.Scope(st.DB, taskID)
	if err != nil {
		logErr("reading the acting task's scope", err) // an empty scope: the agent may act on nothing
	}
	a.Scope = scope
	return a
}

// inPane fills in a's pane and task from a tmux pane and its tags as tmux
// has them, and gives the task's id, "" for none.
func inPane(st *sqlite.Store, a actor.Actor, tmuxPane, wsPane, wsSession string) (actor.Actor, task.ID) {
	paneID, err := resolvePaneTag(st, tmuxPane, wsPane)
	if err != nil {
		logErr("reading the acting pane", err) // the event records without a pane
	}
	a.Pane = paneID
	taskID, err := resolveSessionTag(st, wsSession)
	if err != nil || taskID == "" {
		if err != nil {
			logErr("reading the acting task", err) // the event records without a task
		}
		return a, ""
	}
	if ok, err := task.Exists(st.DB, taskID); !ok {
		logErr("reading the acting task", err) // the event records without a task
		return a, ""
	}
	// The acting task is named by its session's tmux name.
	s, err := session.Get(st, taskID.Qid())
	if err != nil {
		logErr("reading the acting task's session", err) // the event records the task without its name
	}
	a.TaskID, a.Task = string(taskID), s.Name
	return a, taskID
}

// recordEvent adds an event to the log, by the given actor. Failing to record never
// fails the command that changed the task: it warns and carries on.
func recordEvent(st *sqlite.Store, by actor.Actor, e eventlog.Event) {
	e.Actor = by
	if err := eventlog.Record(st.DB, e); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: recording %s for %s: %v\n", e.Kind, e.Task, err)
	}
}

// actingPane is the pane whose PID is the nearest ancestor of self, self included. It stops at
// pid 1, a pid with no parent, or after 64 parents, so a pid seen before ends it too.
func actingPane(self int, parents map[int]int, panes []tmux.Pane) (tmux.Pane, bool) {
	byPID := make(map[int]string, len(panes))
	for _, p := range panes {
		byPID[p.PID] = p.ID
	}
	if id := pane.Of(self, parents, byPID); id != "" {
		for _, p := range panes {
			if p.ID == id {
				return p, true
			}
		}
	}
	return tmux.Pane{}, false
}

// readProcessParents is processTable; tests stand in for it.
var readProcessParents = processTable

// processParents maps each process's pid to its parent's, from ps: none
// when ps fails.
func processParents() map[int]int {
	m, _ := processTable()
	return m
}

// processTable maps each process's pid to its parent's, from ps. A ps
// that lists no process failed too.
func processTable() (map[int]int, error) {
	out, err := process.Table()
	if err != nil {
		return nil, err
	}
	return parseProcessParents(string(out))
}

// parseProcessParents reads ps's "pid ppid" lines.
func parseProcessParents(out string) (map[int]int, error) {
	m := map[int]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			pid, _ := strconv.Atoi(f[0])
			ppid, _ := strconv.Atoi(f[1])
			m[pid] = ppid
		}
	}
	if len(m) == 0 {
		return nil, errors.New("ps listed no processes")
	}
	return m, nil
}
