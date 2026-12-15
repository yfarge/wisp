package command

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string  { return string(qidtest.ID[qid.Task](n)) }
func fakePane(n uint64) string  { return string(qidtest.ID[qid.Pane](n)) }
func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// actingPID is the pane PID this test process runs under in fakeProcesses.
const actingPID = 100

// fakeProcesses stands in for ps and tmux: this process's parent is
// actingPID, a shell, and tmux lists panes, or fails with err, on
// fakeSocket's server unless a pane names another. It forgets the caller
// decided before and after.
func fakeProcesses(t *testing.T, panes []tmux.Pane, err error) {
	t.Helper()
	panes = slices.Clone(panes)
	for i := range panes {
		if panes[i].Socket == "" {
			panes[i].Socket = fakeSocket
		}
	}
	fakeProcessTable(t, []snapshot.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, nil)
	oldPanes := listPanes
	listPanes = func() ([]tmux.Pane, error) { return panes, err }
	t.Cleanup(func() { listPanes = oldPanes })
}

// fakeProcessTable stands in for ps, which lists procs or fails with err.
// It forgets the caller decided before and after.
func fakeProcessTable(t *testing.T, procs []snapshot.Proc, err error) {
	t.Helper()
	old := readProcesses
	readProcesses = func() ([]snapshot.Proc, error) { return procs, err }
	forgetActor()
	t.Cleanup(func() { readProcesses = old; forgetActor() })
}

// fakeSocket is the tmux server fake panes are listed on, and fakeTMUX
// the $TMUX of a process inside it.
const (
	fakeSocket = "/tmp/wisp-test/tmux"
	fakeTMUX   = fakeSocket + ",100,0"
)

// inTmuxPane makes this process one typed into tmux pane, on fakeSocket's
// server: $TMUX and $TMUX_PANE, as tmux sets them.
func inTmuxPane(t *testing.T, pane string) {
	t.Helper()
	t.Setenv("TMUX", fakeTMUX)
	t.Setenv("TMUX_PANE", pane)
}

// Claude among this process's parents, below its pane's shell, makes it
// an agent with no AI_AGENT; Claude above the pane (it started the tmux
// server, or runs the tests) doesn't.
func TestAClaudeParentInThePaneIsAnAgent(t *testing.T) {
	panes := []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}
	for _, c := range []struct {
		name  string
		procs []snapshot.Proc
		want  string
	}{
		{"claude in the pane", []snapshot.Proc{{PID: os.Getpid(), PPID: 150, Args: "wisp"}, {PID: 150, PPID: actingPID, Args: "claude"}, {PID: actingPID, PPID: 1, Args: "-zsh"}}, actor.Agent},
		{"claude above the pane", []snapshot.Proc{{PID: os.Getpid(), PPID: actingPID, Args: "wisp"}, {PID: actingPID, PPID: 50, Args: "-zsh"}, {PID: 50, PPID: 1, Args: "claude"}}, actor.User},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeProcesses(t, panes, nil)
			fakeProcessTable(t, c.procs, nil)
			inTmuxPane(t, "%5") // where you typed it
			if got := caller().Kind; got != c.want {
				t.Errorf("caller().Kind = %s, want %s", got, c.want)
			}
		})
	}
}

// The caller is decided once per process: one ps and one tmux
// list-panes per command, however often it asks.
func TestTheCallerIsDecidedOnce(t *testing.T) {
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	lists, reads := 0, 0
	listed, read := listPanes, readProcesses
	listPanes = func() ([]tmux.Pane, error) { lists++; return listed() }
	readProcesses = func() ([]snapshot.Proc, error) { reads++; return read() }
	t.Setenv("AI_AGENT", "claude-code")
	if first, second := caller(), caller(); first.Kind != actor.Agent || !reflect.DeepEqual(second, first) {
		t.Errorf("caller() = %+v, then %+v; want an agent twice", first, second)
	}
	if !isAgent() {
		t.Error("isAgent() = false after caller found an agent")
	}
	if lists > 1 || reads > 1 {
		t.Errorf("tmux listed panes %d times and ps ran %d times, want at most once each", lists, reads)
	}
}

// When ps fails an agent is still an agent, and hook.log says why.
func TestAnAgentWhosePsFailsIsStillAnAgent(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fakeProcesses(t, []tmux.Pane{{ID: "%5", PID: actingPID, WsPane: fakePane(1), WsSession: fakeTask(1)}}, nil)
	fakeProcessTable(t, nil, errors.New("ps: exit status 1"))
	t.Setenv("AI_AGENT", "claude-code")
	if got := caller().Kind; got != actor.Agent {
		t.Errorf("caller().Kind = %s, want agent", got)
	}
	b, err := os.ReadFile(hookLog())
	if err != nil || !strings.Contains(string(b), "reading this process's parents: ps: exit status 1") {
		t.Errorf("hook.log = %q (%v), want it to say ps failed", b, err)
	}
}

// A token (even one that matches nothing) or AI_AGENT makes an agent;
// CLAUDECODE alone doesn't.
func TestIsAgent(t *testing.T) {
	fakeProcesses(t, nil, tmux.ErrNoServer)
	for _, c := range []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"AI_AGENT", map[string]string{"AI_AGENT": "claude-code"}, true},
		{"a token", map[string]string{wire.EnvAgent: "wa1.junk"}, true},
		{"CLAUDECODE alone", map[string]string{"CLAUDECODE": "1"}, false},
		{"none", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := isAgent(); got != c.want {
				t.Errorf("isAgent() = %v, want %v", got, c.want)
			}
		})
	}
}

// events reads the sandbox's event log.
func (s *sandbox) events(kind, taskName, repo string) []eventlog.Event {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	got, err := eventlog.Find(st.DB, kind, taskName, repo, "")
	if err != nil {
		s.T.Fatal(err)
	}
	return got
}
