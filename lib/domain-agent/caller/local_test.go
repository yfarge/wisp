package caller

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/gateway/tmux"
)

// actingPID is the pane PID this test process runs under in fakeProcesses.
const actingPID = 100

// fakeSocket is the tmux server fake panes are listed on, and fakeTMUX
// the $TMUX of a process inside it.
const (
	fakeSocket = "/tmp/wisp-test/tmux"
	fakeTMUX   = fakeSocket + ",100,0"
)

// fakeTask and fakePane make the ids tmux's tags give panes; each n is
// its own id.
func fakeTask(n uint64) string { return string(qidtest.ID[qid.Task](n)) }
func fakePane(n uint64) string { return string(qidtest.ID[qid.Pane](n)) }

// noSignals clears what this process's environment could say about its
// caller, so a test sets only its own.
func noSignals(t *testing.T) {
	t.Helper()
	for _, k := range []string{actor.EnvToken, actor.EnvAIAgent, actor.EnvClaudeCode, "TMUX", "TMUX_PANE"} {
		t.Setenv(k, "")
	}
}

// fakeProcesses stands in for ps and tmux: this process's parent is
// actingPID, a shell, and tmux lists panes, or fails with err, on
// fakeSocket's server unless a pane names another. It forgets the caller
// decided before and after.
func fakeProcesses(t *testing.T, panes []tmux.Pane, err error) {
	t.Helper()
	noSignals(t)
	panes = slices.Clone(panes)
	for i := range panes {
		if panes[i].Socket == "" {
			panes[i].Socket = fakeSocket
		}
	}
	fakeProcessTable(t, []proc.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, nil)
	oldPanes := listPanes
	listPanes = func() ([]tmux.Pane, error) { return panes, err }
	t.Cleanup(func() { listPanes = oldPanes })
}

// fakeProcessTable stands in for ps, which lists procs or fails with err,
// with the test rule off (boundedByTests). It forgets the caller decided
// before and after.
func fakeProcessTable(t *testing.T, procs []proc.Proc, err error) {
	t.Helper()
	old, bound := readProcesses, boundedByTests
	readProcesses = func() ([]proc.Proc, error) { return procs, err }
	// The fake table lists this process as wisp: the test rule, which
	// would end the walk at it, is off.
	boundedByTests = nil
	ForgetLocal()
	t.Cleanup(func() { readProcesses, boundedByTests = old, bound; ForgetLocal() })
}

// inTmuxPane makes this process one typed into tmux pane, on fakeSocket's
// server: $TMUX and $TMUX_PANE, as tmux sets them.
func inTmuxPane(t *testing.T, pane string) {
	t.Helper()
	t.Setenv("TMUX", fakeTMUX)
	t.Setenv("TMUX_PANE", pane)
}

// localKind is Local's kind, failing the test on its error.
func localKind(t *testing.T) string {
	t.Helper()
	a, err := Local()
	if err != nil {
		t.Fatalf("Local: %v", err)
	}
	return a.Kind
}

// Claude among this process's parents, below its pane's shell, makes it
// an agent with no AI_AGENT; Claude above the pane (it started the tmux
// server, or runs the tests) doesn't.
func TestAClaudeParentInThePaneIsAnAgent(t *testing.T) {
	panes := []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}
	for _, c := range []struct {
		name  string
		procs []proc.Proc
		want  string
	}{
		{"claude in the pane", []proc.Proc{{PID: os.Getpid(), PPID: 150, Args: "wisp"}, {PID: 150, PPID: actingPID, Args: "claude"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, actor.Agent},
		{"claude above the pane", []proc.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 50, Args: "-zsh"}, {PID: 50, PPID: 1, Args: "claude"}}, actor.User},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeProcesses(t, panes, nil)
			fakeProcessTable(t, c.procs, nil)
			inTmuxPane(t, "%5") // where you typed it
			if got := localKind(t); got != c.want {
				t.Errorf("Local().Kind = %s, want %s", got, c.want)
			}
		})
	}
}

// Local is decided once for the same evidence, its error with it: one ps
// and one tmux list-panes per command, however often it asks. Other
// evidence (a test's) is decided again.
func TestLocalIsCachedByItsEvidence(t *testing.T) {
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	fakeProcessTable(t, nil, errors.New("ps: exit status 1"))
	lists, reads := 0, 0
	listed, read := listPanes, readProcesses
	listPanes = func() ([]tmux.Pane, error) { lists++; return listed() }
	readProcesses = func() ([]proc.Proc, error) { reads++; return read() }
	t.Setenv("AI_AGENT", "claude-code")
	first, firstErr := Local()
	second, secondErr := Local()
	if !reflect.DeepEqual(first, actor.Actor{Kind: actor.Agent}) || !reflect.DeepEqual(second, first) {
		t.Errorf("Local() = %+v, then %+v; want an agent, by kind alone, twice", first, second)
	}
	if firstErr == nil || secondErr == nil || firstErr.Error() != secondErr.Error() {
		t.Errorf("Local's errors = %v, then %v; want ps's error twice", firstErr, secondErr)
	}
	if lists != 1 || reads != 1 {
		t.Errorf("tmux listed panes %d times and ps ran %d times, want once each", lists, reads)
	}

	t.Setenv("AI_AGENT", "")
	if a, _ := Local(); a.Kind != actor.User {
		t.Errorf("Local().Kind with AI_AGENT gone = %s, want you", a.Kind)
	}
	if lists != 2 {
		t.Errorf("tmux listed panes %d times, want twice: the evidence changed", lists)
	}
}

// When ps fails an agent is still an agent, and Local says why.
func TestAnAgentWhosePsFailsIsStillAnAgent(t *testing.T) {
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	fakeProcessTable(t, nil, errors.New("ps: exit status 1"))
	t.Setenv("AI_AGENT", "claude-code")
	a, err := Local()
	if a.Kind != actor.Agent {
		t.Errorf("Local().Kind = %s, want agent", a.Kind)
	}
	if err == nil || !strings.Contains(err.Error(), "reading this process's parents: ps: exit status 1") {
		t.Errorf("Local's error = %v, want it to say ps failed", err)
	}
}

// A token, even one that matches nothing, or AI_AGENT makes an agent,
// with no task: Local has no store to look the agent up in.
func TestLocalIsAnAgentUnderAnAgentsToken(t *testing.T) {
	fakeProcesses(t, nil, tmux.ErrNoServer)
	for _, c := range []struct {
		name string
		env  map[string]string
	}{
		{"a token that matches nothing", map[string]string{actor.EnvToken: "wa1.junk"}},
		{"a well-formed token", map[string]string{actor.EnvToken: "wa1." + string(qidtest.ID[qid.Agent](1)) + ".secret"}},
		{"AI_AGENT", map[string]string{actor.EnvAIAgent: "claude-code"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			a, err := Local()
			if err != nil || !reflect.DeepEqual(a, actor.Actor{Kind: actor.Agent}) {
				t.Errorf("Local() = %+v, %v; want an agent, by kind alone", a, err)
			}
		})
	}
}

// With no signal, or CLAUDECODE alone, the caller is you.
func TestLocalIsYouWithNoSignal(t *testing.T) {
	fakeProcesses(t, nil, tmux.ErrNoServer)
	for _, c := range []struct {
		name string
		env  map[string]string
	}{
		{"none", nil},
		{"CLAUDECODE alone", map[string]string{actor.EnvClaudeCode: "1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := localKind(t); got != actor.User {
				t.Errorf("Local().Kind = %s, want you", got)
			}
		})
	}
}
