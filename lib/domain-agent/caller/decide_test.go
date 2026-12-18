package caller_test

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/caller"
	"wisp/lib/gateway/tmux"
)

// The fixture: two wisp panes, A and B, each in its own task's session,
// and an agent open in each. Pane A's shell is pid 100, B's 200. Every
// process the tests list hangs below one of them, or below neither.
var (
	taskA, taskB   = string(qidtest.ID[qid.Task](1)), string(qidtest.ID[qid.Task](2))
	paneA, paneB   = string(qidtest.ID[qid.Pane](1)), string(qidtest.ID[qid.Pane](2))
	agentA, agentB = qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
)

const socket = "/tmp/tmux-501/default"

var panes = []tmux.Pane{
	{ID: "%1", PID: 100, WsPane: paneA, WsSession: taskA, Socket: socket},
	{ID: "%2", PID: 200, WsPane: paneB, WsSession: taskB, Socket: socket},
}

// lookups stands in for the store: agentA holds hash, and each pane's
// tags name its row and task.
func lookups(hash [32]byte) caller.Lookups {
	agents := map[agent.ID]agent.Agent{
		agentA: {ID: agentA, TaskID: qid.Qid(taskA), PaneID: qidtest.ID[qid.Pane](1), Harness: "claude", Open: true, HasToken: true, TokenHash: hash},
		agentB: {ID: agentB, TaskID: qid.Qid(taskB), PaneID: qidtest.ID[qid.Pane](2), Harness: "claude", Open: true},
	}
	open := map[string]agent.ID{paneA: agentA, paneB: agentB}
	names := map[string]string{taskA: "feat-a", taskB: "feat-b"}
	return caller.Lookups{
		AgentByID: func(id agent.ID) (agent.Agent, bool, error) {
			a, ok := agents[id]
			return a, ok, nil
		},
		OpenAgentInPane: func(paneID string) (agent.ID, bool, error) {
			id, ok := open[paneID]
			return id, ok, nil
		},
		PaneOf: func(_, wsPane, wsSession string) (string, string, string, error) {
			if names[wsSession] == "" {
				return wsPane, "", "", nil
			}
			return wsPane, wsSession, names[wsSession], nil
		},
	}
}

// chain lists processes, each the parent of the next: chain(100, "-zsh",
// "claude") is -zsh (pid 100) running claude (pid 101). The last is the
// caller.
func chain(first int, args ...string) []proc.Proc {
	procs := []proc.Proc{}
	for i, a := range args {
		procs = append(procs, proc.Proc{PID: first + i, PPID: first + i - 1, Args: a})
	}
	procs[0].PPID = 1
	return procs
}

// evidence is a caller at the end of procs, with no token, no AI_AGENT
// and no pane hint.
func evidence(procs []proc.Proc) caller.Evidence {
	return caller.Evidence{
		Self:  procs[len(procs)-1].PID,
		Procs: func() ([]proc.Proc, error) { return procs, nil },
		Panes: func() ([]tmux.Pane, error) { return panes, nil },
	}
}

var (
	agentInA = actor.Actor{Kind: actor.Agent, Task: "feat-a", TaskID: taskA, Pane: paneA, AgentID: string(agentA)}
	userInA  = actor.Actor{Kind: actor.User, Task: "feat-a", TaskID: taskA, Pane: paneA}
	noTask   = actor.Actor{Kind: actor.Agent}
)

func decide(t *testing.T, e caller.Evidence, l caller.Lookups) actor.Actor {
	t.Helper()
	a, err := caller.Decide(e, l)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	return a
}

// notRead is a reader a test expects Decide never to call.
func notRead[T any](t *testing.T, what string) func() (T, error) {
	return func() (T, error) {
		t.Errorf("Decide read %s", what)
		var zero T
		return zero, errors.New(what + " read")
	}
}

func TestATokenThatMatchesNamesItsAgent(t *testing.T) {
	tok, hash, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	// From pane B, with no pane in its processes: the token alone names
	// the agent, and ps and tmux are never asked.
	e := caller.Evidence{
		Token:    caller.ClaimOf(tok),
		TmuxPane: "%2",
		Procs:    notRead[[]proc.Proc](t, "the process table"),
		Panes:    notRead[[]tmux.Pane](t, "tmux's panes"),
	}
	if got := decide(t, e, lookups(hash)); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

func TestATokenThatDoesntMatchIsAnAgentWithNoTask(t *testing.T) {
	_, hash, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	stolen, _, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{8}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	noHash, _, err := actor.Issue(string(agentB), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	unknown, _, err := actor.Issue(string(qidtest.ID[qid.Agent](9)), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, tok string }{
		{"another secret for the agent", stolen},
		{"an agent with no token issued", noHash},
		{"an agent that doesn't exist", unknown},
		{"a malformed token", "wa1.junk"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Run from agent A's own pane: a token that doesn't match
			// gets no pane from its processes either.
			e := evidence(chain(100, "-zsh", "claude", "wisp"))
			e.Token, e.TmuxPane = caller.ClaimOf(c.tok), "%1"
			e.Procs, e.Panes = notRead[[]proc.Proc](t, "the process table"), notRead[[]tmux.Pane](t, "tmux's panes")
			if got := decide(t, e, lookups(hash)); !reflect.DeepEqual(got, noTask) {
				t.Errorf("Decide = %+v, want %+v", got, noTask)
			}
		})
	}
}

// The token's agent id names the row, and the row must be that agent:
// a lookup that answers with another agent's row, holding the hash, names
// nobody.
func TestATokenMatchesOnlyTheRowItNames(t *testing.T) {
	tok, hash, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	l := lookups(hash)
	l.AgentByID = func(agent.ID) (agent.Agent, bool, error) {
		return agent.Agent{ID: agentB, TaskID: qid.Qid(taskB), HasToken: true, TokenHash: hash, Open: true}, true, nil
	}
	if got := decide(t, caller.Evidence{Token: caller.ClaimOf(tok)}, l); !reflect.DeepEqual(got, noTask) {
		t.Errorf("Decide = %+v, want %+v", got, noTask)
	}
}

func TestAClaudeParentIsAnAgent(t *testing.T) {
	// zsh → claude → bash → wisp, in pane A, whose pane_pid is zsh.
	e := evidence(chain(100, "-zsh", "/usr/local/bin/claude --model opus", "/bin/bash -c wisp add", "wisp add"))
	e.TmuxPane = "%1"
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

// A pane whose first process is Claude itself (tmux new-window claude)
// counts too.
func TestAPanesOwnClaudeIsAnAgent(t *testing.T) {
	e := evidence(chain(100, "claude", "/bin/bash -c wisp add", "wisp add"))
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

func TestAIAgentIsAnAgent(t *testing.T) {
	e := evidence(chain(100, "-zsh", "sh -c wisp add", "wisp add"))
	e.AIAgent = true
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

// Evidence has no CLAUDECODE: Claude Code sets it in the shells it runs,
// but a caller with no token, no harness among its pane's processes and no
// AI_AGENT is you, wherever CLAUDECODE is set.
func TestClaudecodeAloneIsTheUser(t *testing.T) {
	e := evidence(chain(100, "-zsh", "wisp add"))
	e.TmuxPane, e.TmuxSocket = "%1", socket
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, userInA) {
		t.Errorf("Decide = %+v, want %+v", got, userInA)
	}
}

func TestAnAgentOutsideAnyPaneHasNoTask(t *testing.T) {
	for _, c := range []struct {
		name  string
		panes func() ([]tmux.Pane, error)
	}{
		{"a process under no pane", func() ([]tmux.Pane, error) { return panes, nil }},
		{"no tmux server", func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := evidence(chain(500, "-zsh", "wisp add"))
			e.AIAgent, e.TmuxPane, e.TmuxSocket, e.Panes = true, "%1", socket, c.panes
			if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, noTask) {
				t.Errorf("Decide = %+v, want %+v", got, noTask)
			}
		})
	}
}

func TestTheTmuxPaneHintCantWidenAnAgent(t *testing.T) {
	// The agent's process runs in pane A, and names pane B.
	e := evidence(chain(100, "-zsh", "claude", "wisp add"))
	e.TmuxPane, e.TmuxSocket = "%2", socket
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

// A pane on the way ends the walk: a Claude above it, such as the one that
// started the tmux server, doesn't count.
func TestAHarnessAboveThePaneDoesntCount(t *testing.T) {
	e := evidence(append(chain(10, "claude", "tmux new-session"),
		proc.Proc{PID: 100, PPID: 11, Args: "-zsh"}, proc.Proc{PID: 101, PPID: 100, Args: "wisp add"}))
	e.TmuxPane, e.TmuxSocket = "%1", socket
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, userInA) {
		t.Errorf("Decide = %+v, want %+v", got, userInA)
	}
}

// A Claude with no pane of wispd's server on the way (it runs in another
// tmux server, a plain terminal or an IDE) still runs the caller: the walk
// goes on to pid 1, and the caller is an agent with no task.
func TestAClaudeOutsideTheServersPanesIsAnAgentWithNoTask(t *testing.T) {
	procs := chain(500, "/System/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal", "-zsh",
		"/usr/local/bin/claude --model opus", "/bin/zsh -c wisp rm", "wisp rm")
	for _, c := range []struct {
		name  string
		panes func() ([]tmux.Pane, error)
	}{
		{"no tmux server", func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }},
		{"no panes listed", func() ([]tmux.Pane, error) { return nil, nil }},
		{"panes listed, none on the way", func() ([]tmux.Pane, error) { return panes, nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := evidence(procs)
			e.Panes = c.panes
			if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, noTask) {
				t.Errorf("Decide = %+v, want %+v", got, noTask)
			}
		})
	}
}

// In a test binary the test's own process ends the walk, as a pane
// would: the Claude that runs go test is above it, and the test's
// commands are yours.
func TestTheTestProcessEndsTheWalkInTests(t *testing.T) {
	self := os.Getpid()
	procs := []proc.Proc{
		{PID: 500, PPID: 1, Args: "claude"},
		{PID: self, PPID: 500, Args: "/tmp/go-build1/b001/cli.test -test.paniconexit0"},
		{PID: self + 1, PPID: self, Args: "wisp rm"},
	}
	e := evidence(procs)
	e.Panes = func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user", got)
	}
}

// A test build of wisp stops the walk at a go test binary by its name.
// With the test rule off, as in the shipped build, that name is no bound:
// the Claude above it still counts.
func TestOnlyATestBuildStopsAtAGoTestBinary(t *testing.T) {
	for _, c := range []struct {
		name string
		rule func(*testing.T)
		want actor.Actor
	}{
		{"a test build", caller.WithTestBuildBound, actor.Actor{Kind: actor.User}},
		{"the shipped build", caller.WithoutTestBound, noTask},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.rule(t)
			e := evidence(chain(500, "claude", "-zsh", "/tmp/go-build1/b001/x.test", "wisp rm"))
			e.Panes = func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }
			if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Decide = %+v, want %+v", got, c.want)
			}
		})
	}
}

// tmux failing leaves no pane, and the walk still counts a Claude.
func TestTmuxFailingStillCountsAClaudeParent(t *testing.T) {
	e := evidence(chain(500, "-zsh", "claude", "wisp rm"))
	e.Panes = func() ([]tmux.Pane, error) { return nil, errors.New("tmux list-panes: exit status 1") }
	got, err := caller.Decide(e, lookups([32]byte{}))
	if !reflect.DeepEqual(got, noTask) || err == nil || !strings.Contains(err.Error(), "reading the acting pane: tmux list-panes") {
		t.Errorf("Decide = %+v, %v; want %+v and tmux's error", got, err, noTask)
	}
}

// A plain terminal with no tmux, and no harness on the way, is you.
func TestAPlainTerminalOutsideTmuxIsTheUser(t *testing.T) {
	e := evidence(chain(500, "/System/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal", "-zsh", "wisp rm"))
	e.Panes = func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user", got)
	}
}

// With no pane, ps failing still leaves the parent signal out: a caller
// whose only evidence is a harness parent that can't be checked is you,
// and Decide says why.
func TestNoPaneAndAnUnreadableProcessTableIsTheUser(t *testing.T) {
	e := evidence(chain(500, "-zsh", "claude", "wisp rm"))
	e.Panes = func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }
	e.Procs = func() ([]proc.Proc, error) { return nil, errors.New("ps: exit status 1") }
	got, err := caller.Decide(e, lookups([32]byte{}))
	if !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user", got)
	}
	if err == nil || !strings.Contains(err.Error(), "reading this process's parents: ps: exit status 1") {
		t.Errorf("Decide's error = %v, want it to say ps failed", err)
	}
}

// A process table that can't be read leaves the parent signal out, and
// says why: you stay you, with your pane, and an AI_AGENT agent has no
// pane.
func TestAnUnreadableProcessTableLeavesTheParentOut(t *testing.T) {
	for _, c := range []struct {
		name    string
		aiAgent bool
		want    actor.Actor
	}{
		{"you", false, userInA},
		{"an agent", true, noTask},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := evidence(chain(100, "-zsh", "claude", "wisp add"))
			e.Procs = func() ([]proc.Proc, error) { return nil, errors.New("ps: exit status 1") }
			e.AIAgent, e.TmuxPane, e.TmuxSocket = c.aiAgent, "%1", socket
			got, err := caller.Decide(e, lookups([32]byte{}))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Decide = %+v, want %+v", got, c.want)
			}
			if err == nil || !strings.Contains(err.Error(), "reading this process's parents: ps: exit status 1") {
				t.Errorf("Decide's error = %v, want it to say ps failed", err)
			}
		})
	}
}

// tmux failing (not for want of a server) is an error, and leaves the
// caller with no pane.
func TestTmuxFailingLeavesNoPane(t *testing.T) {
	e := evidence(chain(100, "-zsh", "claude", "wisp add"))
	e.Panes = func() ([]tmux.Pane, error) { return nil, errors.New("tmux list-panes: exit status 1") }
	e.AIAgent = true
	got, err := caller.Decide(e, lookups([32]byte{}))
	if !reflect.DeepEqual(got, noTask) || err == nil || !strings.Contains(err.Error(), "reading the acting pane: tmux list-panes") {
		t.Errorf("Decide = %+v, %v; want %+v and tmux's error", got, err, noTask)
	}
}

// Pane ids repeat across tmux servers: a hint from another server names
// no pane on this one.
func TestAPaneHintFromAnotherServerIsNone(t *testing.T) {
	e := evidence(chain(500, "-zsh", "wisp add"))
	e.TmuxPane, e.TmuxSocket = "%1", "/tmp/tmux-501/other"
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user with no pane", got)
	}
}

// A lookup that fails still decides the kind, as restricted as it can be,
// and says why.
func TestALookupThatFailsIsAnError(t *testing.T) {
	tok, hash, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	l := lookups(hash)
	l.AgentByID = func(agent.ID) (agent.Agent, bool, error) {
		return agent.Agent{}, false, errors.New("database is locked")
	}
	got, err := caller.Decide(caller.Evidence{Token: caller.ClaimOf(tok)}, l)
	if !reflect.DeepEqual(got, noTask) || err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Errorf("Decide = %+v, %v; want %+v and the lookup's error", got, err, noTask)
	}
}

// A token whose agent has ended names no task: the Claude it was issued to
// quit, or another agent took its pane, and what still holds the token
// (a background shell it left) acts on nothing.
func TestAnEndedAgentsTokenHasNoTask(t *testing.T) {
	tok, hash, err := actor.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, actor.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	l := lookups(hash)
	open := l.AgentByID
	l.AgentByID = func(id agent.ID) (agent.Agent, bool, error) {
		a, ok, err := open(id)
		a.Open = false
		return a, ok, err
	}
	e := caller.Evidence{
		Token: caller.ClaimOf(tok),
		Procs: notRead[[]proc.Proc](t, "the process table"),
		Panes: notRead[[]tmux.Pane](t, "tmux's panes"),
	}
	if got := decide(t, e, l); !reflect.DeepEqual(got, noTask) {
		t.Errorf("Decide = %+v, want %+v", got, noTask)
	}
}

// A pane listed with no server socket can't vouch for a hint that names
// one: pane ids repeat across servers.
func TestAPaneThatDoesntSayItsServerCantVouchForAHint(t *testing.T) {
	e := evidence(chain(500, "-zsh", "wisp add"))
	e.TmuxPane, e.TmuxSocket = "%1", socket
	e.Panes = func() ([]tmux.Pane, error) {
		bare := append([]tmux.Pane{}, panes...)
		bare[0].Socket = ""
		return bare, nil
	}
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user with no pane", got)
	}
}

// A caller the process table doesn't list has gone (its connection
// outlived it), so nothing can say it isn't an agent: it is an agent with
// no task, whatever pane it names. A live client is always listed: it is
// mid-request.
// That holds with no tmux server too: ps is read whatever tmux lists.
func TestACallerThatHasGoneIsAnAgentWithNoTask(t *testing.T) {
	for _, c := range []struct {
		name  string
		panes func() ([]tmux.Pane, error)
	}{
		{"panes listed", func() ([]tmux.Pane, error) { return panes, nil }},
		{"no tmux server", func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := evidence(chain(100, "-zsh"))
			e.Self, e.TmuxPane, e.TmuxSocket, e.Panes = 999, "%1", socket, c.panes
			if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, noTask) {
				t.Errorf("Decide = %+v, want %+v", got, noTask)
			}
		})
	}
}
