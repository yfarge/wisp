package command

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// isAgent reports whether this wisp runs under an agent: Claude Code sets
// CLAUDECODE=1 in the commands it runs.
func isAgent() bool { return os.Getenv("CLAUDECODE") == "1" }

// refuseAgent stops a command an agent may not run: it's the user's call.
// The policy file says which resource/action pairs that covers.
func refuseAgent(resource, action string) {
	a := actor.Actor{Kind: actor.User}
	if isAgent() {
		a.Kind = actor.Agent
	}
	if err := policycheck.Check(a, resource, action); err != nil {
		fatal("%v", err)
	}
}

// currentActor is who is running this command: the user or an agent, and
// the task and pane it runs from when that's a pane in a wisp session. For
// the user it says where the command was typed. The task is the one the
// pane's session is tagged with, so a pane wisp never tagged still has its
// task; a tag whose task is gone gives none, so that agent's new task has
// no parent.
func currentActor(st *sqlite.Store) actor.Actor {
	a := actor.Actor{Kind: actor.User}
	if isAgent() {
		a.Kind = actor.Agent
	}
	tp := os.Getenv("TMUX_PANE")
	if tp == "" {
		return a
	}
	paneID, err := resolvePaneTag(st, tp, wsPaneOf(tp))
	if err != nil {
		logErr("reading the acting pane", err) // the event records without a pane
	}
	a.Pane = paneID
	taskID, err := resolveSessionTag(st, wsSessionOf(tp))
	if err != nil || taskID == "" {
		if err != nil {
			logErr("reading the acting task", err) // the event records without a task
		}
		return a
	}
	if _, err := task.GetTask(st, taskID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logErr("reading the acting task", err) // the event records without a task
		}
		return a
	}
	// The acting task is named by its session's tmux name.
	s, err := session.Get(st, taskID.Qid())
	if err != nil {
		logErr("reading the acting task's session", err) // the event records the task without its name
	}
	a.TaskID, a.Task = string(taskID), s.Name
	return a
}

// recordEvent adds an event to the log, by the given actor. Failing to record never
// fails the command that changed the task: it warns and carries on.
func recordEvent(st *sqlite.Store, by actor.Actor, e eventlog.Event) {
	e.Actor = by
	if err := eventlog.Record(st.DB, e); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: recording %s for %s: %v\n", e.Kind, e.Task, err)
	}
}
