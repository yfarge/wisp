package caller

import (
	"context"
	"os"
	"strings"
	"sync"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/tmux"
)

// Local decides who runs this process from its own evidence (the
// environment, the process tree, tmux), with no store: User or Agent,
// never which agent. It caches the decision and its error by the
// evidence's variables, so ps and tmux are read once per command; the
// caller logs the error. The kind never depends on the store: a token
// that matches nothing is an agent's too. A command refused to agents
// checks it before it reaches wispd, since some run while wispd is down.
func Local() (actor.Actor, error) {
	env := evidenceKey()
	localMu.Lock()
	defer localMu.Unlock()
	if decided != nil && decided.env == env {
		return decided.a, decided.err
	}
	a, err := Decide(evidence(), Lookups{
		AgentByID:       func(agent.ID) (agent.Agent, bool, error) { return agent.Agent{}, false, nil },
		OpenAgentInPane: func(string) (agent.ID, bool, error) { return "", false, nil },
		PaneOf:          func(string, string, string) (string, string, string, error) { return "", "", "", nil },
	})
	decided = &decision{env: env, a: actor.Actor{Kind: a.Kind}, err: err}
	return decided.a, decided.err
}

// ForgetLocal drops the caller decided so far; tests call it.
func ForgetLocal() {
	localMu.Lock()
	defer localMu.Unlock()
	decided = nil
}

// decision is this process's caller, once decided, by kind, with what
// failed while deciding it: for the environment's evidence env
// (evidenceKey).
type decision struct {
	env string
	a   actor.Actor
	err error
}

var (
	localMu sync.Mutex
	decided *decision // the caller decided last
)

// evidenceKey is the evidence this process's environment gives, as one
// string: a caller decided for another (a test's) is decided again.
func evidenceKey() string {
	return strings.Join([]string{os.Getenv(actor.EnvToken), os.Getenv(actor.EnvAIAgent), os.Getenv("TMUX_PANE"), os.Getenv("TMUX")}, "\x00")
}

// evidence is what this process knows about itself for Decide. It reads
// ps and tmux when Decide first asks, and only then. $TMUX_PANE is a
// hint only inside tmux: without $TMUX it is a stale copy, as the client
// and wispd take it too.
func evidence() Evidence {
	socket, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	hint := os.Getenv("TMUX_PANE")
	if socket == "" {
		hint = ""
	}
	return Evidence{
		Self:       os.Getpid(),
		Procs:      readOnce(readProcesses),
		Panes:      readOnce(listPanes),
		Token:      ClaimOf(os.Getenv(actor.EnvToken)),
		AIAgent:    os.Getenv(actor.EnvAIAgent) != "",
		TmuxPane:   hint,
		TmuxSocket: socket,
	}
}

// listPanes is tmux's pane list, and tests stand in for it.
var listPanes = tmux.ListPanes

// readProcesses is processes' ps, with its error; tests stand in for it.
var readProcesses = func() ([]proc.Proc, error) { return process.Procs(context.Background()) }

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
