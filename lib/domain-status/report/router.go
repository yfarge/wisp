package report

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
)

// RouterHook is one of the hook router's events: the blocks of a call it
// refused, or its own failure, after which it let the call through.
type RouterHook struct {
	// At is when the router ran: its events are stamped then.
	At time.Time
	// Event is the call's tool event, PreToolUse or PostToolUse.
	Event string
	// Cwd is the call's folder: the call's task is the one whose folder
	// holds it. "" when the router read none.
	Cwd string
	// Tool and Blocks are a refused call's: its tool, and each repo's
	// refusal. Error is the router's own failure.
	Tool   string
	Blocks []RouterBlock
	Error  string
}

// RouterBlock is one repo's refusal of a call: the hook's command line or
// the rule that refused it, and what the call works on.
type RouterBlock struct{ Repo, Hook, Target string }

// ApplyRouter records a router's event in the caller's transaction: its
// failure as router_error, else each block as a hook_blocked event. A
// failure on a PreToolUse marks the agent unsure (turn.Unsure): the
// router asked you and recorded no call. One that names no agent marks
// every open agent unsure (turn.UnsureAll).
// Each is in the task whose folder holds the call's (router_error may have
// none), by the agent open in tmux pane p, whose tags are as tmux holds
// them: a router runs as the agent whose tool call it routes. With no
// pane (p's WsPane ""), or one outside a wisp session, the agent isn't
// named. A blocked call outside any task is an error: wispd routed it to a
// task's repos.
func ApplyRouter(tx *sql.Tx, p tmux.Pane, h RouterHook) error {
	by, err := routerAgent(tx, p)
	if err != nil {
		return err
	}
	t, err := callTask(tx, h.Cwd)
	if err != nil {
		return err
	}
	if h.Error != "" && h.Event == "PreToolUse" {
		// The router asked you and recorded no call: wispd can't be sure it
		// heard every call of the agent until its turn ends. With no agent
		// named, the call may be any agent's: every open one is unsure
		// (7b.40 N1).
		at := h.At
		if at.IsZero() {
			at = time.Now()
		}
		mark := turn.UnsureAll(tx, at)
		if by.AgentID != "" {
			mark = turn.Unsure(tx, agent.ID(by.AgentID), at)
		}
		if mark != nil {
			return mark
		}
	}
	if h.Error != "" {
		e := log.Event{At: h.At, Kind: log.RouterError, Actor: by, Detail: map[string]any{"event": h.Event, "error": h.Error}}
		if t != nil {
			e.Task, e.TaskID = t.Name, t.ID.Qid()
		}
		return log.Record(tx, e)
	}
	if len(h.Blocks) == 0 {
		return nil
	}
	if t == nil {
		return fmt.Errorf("the blocked call's folder %s is in no task", h.Cwd)
	}
	for _, b := range h.Blocks {
		if err := log.Record(tx, log.Event{At: h.At, Kind: log.HookBlocked, Task: t.Name, TaskID: t.ID.Qid(), Repo: b.Repo, Actor: by,
			Detail: map[string]any{"event": h.Event, "tool": h.Tool, "hook": b.Hook, "repo": b.Repo, "target": b.Target}}); err != nil {
			return err
		}
	}
	return nil
}

// callTask is the task whose folder holds cwd: nil for none.
func callTask(tx *sql.Tx, cwd string) (*task.Task, error) {
	if cwd == "" {
		return nil, nil
	}
	t, err := task.Current(tx, cwd)
	if errors.Is(err, task.ErrNotInTask) {
		return nil, nil
	}
	return t, err
}

// routerAgent is the agent whose tool call the router routed: the agent
// open in its pane, with the pane and its task, as far as p's tags name
// them.
func routerAgent(tx *sql.Tx, p tmux.Pane) (actor.Actor, error) {
	by := actor.Actor{Kind: actor.Agent}
	if p.WsPane == "" {
		return by, nil
	}
	paneID, taskID, name, err := PaneOf(tx, p.WsPane, p.WsSession)
	if err != nil {
		return by, err
	}
	if paneID == "" || taskID == "" {
		return by, nil
	}
	by.Pane, by.TaskID, by.Task = paneID, taskID, name
	id, ok, err := agent.CurrentIn(tx, pane.ID(paneID))
	if err != nil {
		return by, err
	}
	if ok {
		by.AgentID = string(id)
	}
	return by, nil
}
