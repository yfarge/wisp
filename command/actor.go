package command

import (
	"context"
	"os"
	"strings"
	"sync"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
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
		return decided.a
	}
	a, err := agentcaller.Decide(evidence(), agentcaller.Lookups{
		AgentByID:       func(agent.ID) (agent.Agent, bool, error) { return agent.Agent{}, false, nil },
		OpenAgentInPane: func(string) (agent.ID, bool, error) { return "", false, nil },
		PaneOf:          func(string, string, string) (string, string, string, error) { return "", "", "", nil },
	})
	logErr("deciding who is calling", err) // the kind as decided without what failed
	decided = &decision{env: env, a: actor.Actor{Kind: a.Kind}}
	return decided.a
}

// decision is this process's caller, once decided, by kind: for the
// environment's evidence env (evidenceKey), so ps and tmux are read once
// per command.
type decision struct {
	env string
	a   actor.Actor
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

// listPanes is tmux's pane list, and tests stand in for it.
var listPanes = tmux.ListPanes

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
var readProcesses = func() ([]proc.Proc, error) { return process.Procs(context.Background()) }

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
