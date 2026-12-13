package command

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// isAgent reports whether an agent runs this wisp, as caller.Decide
// decides it.
func isAgent() bool { return caller().Kind == actor.Agent }

// refuseAgent returns a *policycheck.Refusal when the policy keeps an agent
// from running this command on this target, and nil otherwise. The policy
// file says which resource/action pairs it covers; f says what the target
// is, for the rules that ask whether it's in the agent's scope. Call it
// once the target is resolved.
func refuseAgent(by actor.Actor, resource, action string, f policycheck.Facts) error {
	return policycheck.CheckActor(by, resource, action, f)
}

// caller is who runs this command by kind alone, with no task or scope:
// enough for a rule that always refuses, before the store is open. The
// kind never depends on the store: a token that matches nothing is an
// agent's too.
func caller() actor.Actor {
	env := evidenceKey()
	if decided != nil && decided.env == env {
		return actor.Actor{Kind: decided.a.Kind}
	}
	ev := evidenceFor(env)
	a, err := agentcaller.Decide(ev, agentcaller.Lookups{
		AgentByID:       func(agent.ID) (agent.Agent, bool, error) { return agent.Agent{}, false, nil },
		OpenAgentInPane: func(string) (agent.ID, bool, error) { return "", false, nil },
		PaneOf:          func(string, string, string) (string, string, string, error) { return "", "", "", nil },
	})
	logErr("deciding who is calling", err) // the kind as decided without what failed
	decided = &decision{env: env, ev: ev, a: actor.Actor{Kind: a.Kind}}
	return decided.a
}

// envCaller is who runs this command by its environment alone: an agent
// when it holds a token (WISP_AGENT) or AI_AGENT is set. Only `wisp _run`
// asks this way. wisp starts it, as the run's caller, from an agent's
// command too: its parents are then that agent's (runInChild waits on it,
// and detach's parent may still run when it starts), so they are no
// evidence, and ResumeEnv leaves the agent's variables out of its
// environment. It goes with _run in 7b.31.
func envCaller() actor.Actor {
	if os.Getenv(actor.EnvToken) != "" || os.Getenv(actor.EnvAIAgent) != "" {
		return actor.Actor{Kind: actor.Agent}
	}
	return actor.Actor{Kind: actor.User}
}

// currentActor is who is running this command, as caller.Decide decides
// it from this process's evidence: the user or an agent, and the task and
// pane it runs from when that's a pane in a wisp session. The task is the
// one the pane's session is tagged with, so a pane wisp never tagged still
// has its task; a tag whose task is gone gives none, so that agent's new
// task has no parent.
//
// For the user the pane is $TMUX_PANE, where the command was typed. An
// agent's pane is the one its own process runs under, never $TMUX_PANE,
// which it can set: its task decides its scope, what it may act on. The
// scope is that task, its sub tasks and their worktrees; an agent with no
// pane, or whose pane's session names no task, has an empty one. The
// actor is read once per process and store, so once per command, however
// often the command asks.
func currentActor(st *sqlite.Store) actor.Actor {
	env := evidenceKey()
	if decided != nil && decided.env == env && decided.store == st.Path {
		return decided.a
	}
	ev := evidenceFor(env)
	a, err := agentcaller.Decide(ev, storeLookups(st))
	logErr("deciding who is calling", err) // the caller as decided without what failed
	if a.Kind == actor.Agent && a.TaskID != "" {
		a.Scope = agentScope(st, a.TaskID)
	}
	decided = &decision{env: env, ev: ev, store: st.Path, a: a}
	return a
}

// decision is this process's caller, once decided: from the environment's
// evidence (evidenceKey) and what ps and tmux said (ev), with the store at
// store ("" for none, the kind alone).
type decision struct {
	env, store string
	ev         agentcaller.Evidence
	a          actor.Actor
}

// evidenceFor is this process's evidence for the environment env: the one
// decided with last when env is the same, so a second decision (caller,
// then currentActor) reads ps and tmux no more, only the store.
func evidenceFor(env string) agentcaller.Evidence {
	if decided != nil && decided.env == env {
		return decided.ev
	}
	return evidence()
}

// decided is the caller decided last.
var decided *decision

// forgetActor drops the caller decided so far; tests call it.
func forgetActor() { decided = nil }

// evidenceKey is the evidence this process's environment gives, as one
// string: a caller decided for another (a test's) is decided again.
func evidenceKey() string {
	return strings.Join([]string{os.Getenv(actor.EnvToken), os.Getenv(actor.EnvAIAgent), os.Getenv("TMUX_PANE"), os.Getenv("TMUX")}, "\x00")
}

// evidence is what this process knows about itself for caller.Decide. It
// reads ps and tmux when Decide first asks, and only then. $TMUX_PANE is
// a hint only inside tmux: without $TMUX it is a stale copy, as the
// client and wispd take it too.
func evidence() agentcaller.Evidence {
	socket, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	hint := os.Getenv("TMUX_PANE")
	if socket == "" {
		hint = ""
	}
	return agentcaller.Evidence{
		Self:       os.Getpid(),
		Procs:      readOnce(readProcesses),
		Panes:      readOnce(listPanes),
		Token:      agentcaller.ClaimOf(os.Getenv(actor.EnvToken)),
		AIAgent:    os.Getenv(actor.EnvAIAgent) != "",
		TmuxPane:   hint,
		TmuxSocket: socket,
	}
}

// readOnce is read, run on the first call only; later calls get what it
// gave then.
func readOnce[T any](read func() (T, error)) func() (T, error) {
	var (
		once sync.Once
		v    T
		err  error
	)
	return func() (T, error) {
		once.Do(func() { v, err = read() })
		return v, err
	}
}

// readProcesses is processes' ps, with its error; tests stand in for it.
var readProcesses = snapshot.Procs

// storeLookups are caller.Decide's store reads, from st.
func storeLookups(st *sqlite.Store) agentcaller.Lookups {
	return agentcaller.Lookups{
		AgentByID: func(id agent.ID) (agent.Agent, bool, error) { return agent.ByID(st.DB, id) },
		OpenAgentInPane: func(paneID string) (agent.ID, bool, error) {
			return agent.Current(st, pane.ID(paneID))
		},
		PaneOf: func(tmuxPane, wsPane, wsSession string) (string, string, string, error) {
			return paneOf(st, tmuxPane, wsPane, wsSession)
		},
	}
}

// agentScope is what an agent whose task is taskID may act on: empty when
// it can't be read.
func agentScope(st *sqlite.Store, taskID string) actor.Scope {
	id, err := task.ParseID(taskID)
	if err == nil {
		var scope actor.Scope
		if scope, err = subtasks.Scope(st.DB, id); err == nil {
			return scope
		}
	}
	logErr("reading the acting task's scope", err) // an empty scope: the agent may act on nothing
	return actor.Scope{}
}

// paneOf reads a tmux pane's tags as its pane's id and its task's id and
// name: "" for each it can't name. A pane tag that names no row is
// re-tagged (resolvePaneTag). It still gives what it read when a later
// read fails.
func paneOf(st *sqlite.Store, tmuxPane, wsPane, wsSession string) (paneID, taskID, name string, err error) {
	paneID, err = resolvePaneTag(st, tmuxPane, wsPane)
	if err != nil {
		err = fmt.Errorf("reading the acting pane: %w", err) // no pane
	}
	id, terr := resolveSessionTag(st, wsSession)
	if terr != nil || id == "" {
		if terr != nil {
			err = errors.Join(err, fmt.Errorf("reading the acting task: %w", terr)) // no task
		}
		return paneID, "", "", err
	}
	if ok, terr := task.Exists(st.DB, id); !ok {
		if terr != nil {
			err = errors.Join(err, fmt.Errorf("reading the acting task: %w", terr)) // no task
		}
		return paneID, "", "", err
	}
	// The acting task is named by its session's tmux name.
	s, serr := session.Get(st, id.Qid())
	if serr != nil {
		err = errors.Join(err, fmt.Errorf("reading the acting task's session: %w", serr)) // the task without its name
	}
	return paneID, string(id), s.Name, err
}

// recordEvent adds an event to the log, by the given actor. Failing to record never
// fails the command that changed the task: it warns and carries on.
func recordEvent(st *sqlite.Store, by actor.Actor, e eventlog.Event) {
	e.Actor = by
	if err := eventlog.Record(st.DB, e); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: recording %s for %s: %v\n", e.Kind, e.Task, err)
	}
}

// withoutAgentVars is a shell command line that runs line without an
// agent's variables (actor.AgentVars), for what tmux runs for you: a
// server started under an agent hands them to everything it runs.
func withoutAgentVars(line string) string {
	words := []string{"env"}
	for _, name := range actor.AgentVars() {
		words = append(words, "-u", name)
	}
	return strings.Join(append(words, line), " ")
}
