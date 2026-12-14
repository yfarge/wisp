package caller_test

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/snapshot"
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
func chain(first int, args ...string) []snapshot.Proc {
	procs := []snapshot.Proc{}
	for i, a := range args {
		procs = append(procs, snapshot.Proc{PID: first + i, PPID: first + i - 1, Args: a})
	}
	procs[0].PPID = 1
	return procs
}

// evidence is a caller at the end of procs, with no token, no AI_AGENT
// and no pane hint.
func evidence(procs []snapshot.Proc) caller.Evidence {
	return caller.Evidence{
		Self:    procs[len(procs)-1].PID,
		Procs:   func() ([]snapshot.Proc, error) { return procs, nil },
		Panes:   func() ([]tmux.Pane, error) { return panes, nil },
		StartOf: func(int) (time.Time, error) { return shellStart, nil },
	}
}

// shellStart is when every process evidence lists started, as ps gives
// it: to the second.
var shellStart = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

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
	tok, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	// From pane B, with no pane in its processes: the token alone names
	// the agent, and ps and tmux are never asked.
	e := caller.Evidence{
		Token:    caller.ClaimOf(tok),
		TmuxPane: "%2",
		Procs:    notRead[[]snapshot.Proc](t, "the process table"),
		Panes:    notRead[[]tmux.Pane](t, "tmux's panes"),
	}
	if got := decide(t, e, lookups(hash)); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("Decide = %+v, want %+v", got, agentInA)
	}
}

func TestATokenThatDoesntMatchIsAnAgentWithNoTask(t *testing.T) {
	_, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	stolen, _, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{8}, caller.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	noHash, _, err := caller.Issue(string(agentB), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	unknown, _, err := caller.Issue(string(qidtest.ID[qid.Agent](9)), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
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
			e.Procs, e.Panes = notRead[[]snapshot.Proc](t, "the process table"), notRead[[]tmux.Pane](t, "tmux's panes")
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
	tok, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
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

// A harness counts only between the caller and its pane's first process:
// the Claude that runs `go test`, or that started the tmux server, is
// above it. With no pane on the way, no parent counts.
func TestAHarnessAboveThePaneDoesntCount(t *testing.T) {
	for _, c := range []struct {
		name  string
		procs []snapshot.Proc
		want  actor.Actor
	}{
		{"a tmux server started under Claude", append(chain(10, "claude", "tmux new-session"),
			snapshot.Proc{PID: 100, PPID: 11, Args: "-zsh"}, snapshot.Proc{PID: 101, PPID: 100, Args: "wisp add"}), userInA},
		{"a Claude with no pane below it", chain(500, "claude", "go test ./...", "wisp add"), actor.Actor{Kind: actor.User}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := evidence(c.procs)
			e.TmuxPane, e.TmuxSocket = "%1", socket
			if c.want.Pane == "" {
				e.TmuxPane = ""
			}
			if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Decide = %+v, want %+v", got, c.want)
			}
		})
	}
}

// With no pane listed there is no pane to bound the walk: ps isn't read.
func TestNoTmuxServerIsTheUserWithoutReadingPs(t *testing.T) {
	e := caller.Evidence{
		Self:  42,
		Procs: notRead[[]snapshot.Proc](t, "the process table"),
		Panes: func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer },
	}
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, actor.Actor{Kind: actor.User}) {
		t.Errorf("Decide = %+v, want the user", got)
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
			e.Procs = func() ([]snapshot.Proc, error) { return nil, errors.New("ps: exit status 1") }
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
	tok, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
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
	tok, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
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
		Procs: notRead[[]snapshot.Proc](t, "the process table"),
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
func TestACallerThatHasGoneIsAnAgentWithNoTask(t *testing.T) {
	e := evidence(chain(100, "-zsh"))
	e.Self, e.TmuxPane, e.TmuxSocket = 999, "%1", socket
	if got := decide(t, e, lookups([32]byte{})); !reflect.DeepEqual(got, noTask) {
		t.Errorf("Decide = %+v, want %+v", got, noTask)
	}
}

// withCalls is l with agentA's calls in flight as f, and every other
// agent's as none seen.
func withCalls(l caller.Lookups, f turn.InFlight) caller.Lookups {
	l.CallsInFlight = func(agentID string) (turn.InFlight, error) {
		if agentID == string(agentA) {
			return f, nil
		}
		return turn.InFlight{Approved: true}, nil
	}
	l.Unapplied = func() (bool, error) { return false, nil }
	return l
}

// bang is a command you type with ! in Claude in pane A: the shell Claude
// runs it in, under Claude.
var bang = chain(100, "-zsh", "claude", "/bin/zsh -c wisp title x", "wisp title x")

// Decision 37 (7b-5 F16): a caller in an agent's process tree is you when
// wispd has seen that agent's Bash calls, none is a background job's, and
// every call in flight had a permission prompt: none in flight counts.
// Then it is you in the agent's pane and task.
func TestABangCommandIsTheUsers(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Approved: true})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, userInA) {
		t.Errorf("a ! command with no Bash call in flight = %+v, want %+v", got, userInA)
	}
}

// A Bash call in flight that had no prompt is the agent's: wisp can't
// tell its commands from yours.
func TestAToolCallIsTheAgents(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Calls: 1})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("a caller beside a call in flight = %+v, want %+v", got, agentInA)
	}
}

// A call you approved at a permission prompt is yours.
func TestAnApprovedToolCallIsTheUsers(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Calls: 1, Approved: true})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, userInA) {
		t.Errorf("a caller beside an approved call = %+v, want %+v", got, userInA)
	}
}

// One unapproved call beside approved ones keeps the agent: every call in
// flight must have been approved.
func TestAnUnapprovedParallelCallKeepsTheAgent(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Calls: 2})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("a caller beside an unapproved parallel call = %+v, want %+v", got, agentInA)
	}
}

// A conversation that started a background Bash job stays the agent's,
// whatever else is in flight: the job runs on after its call.
func TestABackgroundCallKeepsTheConversationTheAgents(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Approved: true, Background: true})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("a caller in a conversation with a background job = %+v, want %+v", got, agentInA)
	}
}

// An agent whose Bash calls wispd never saw (its folder loads no router,
// or it hasn't run one yet) stays the agent: no call in flight says
// nothing then.
func TestAConversationWispdNeverHeardIsTheAgents(t *testing.T) {
	l := withCalls(lookups([32]byte{}), turn.InFlight{Approved: true})
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("a caller of an agent wispd never heard = %+v, want %+v", got, agentInA)
	}
}

// A ! command's shell holds the agent's token, which Claude's children
// inherit: the rule runs after the token too. Its parents are read only
// when the calls in flight would make it you.
func TestABangCommandWithTheTokenIsTheUsers(t *testing.T) {
	tok, hash := tokenOfA(t)
	e := evidence(bang)
	e.Token = caller.ClaimOf(tok)
	if got := decide(t, e, withCalls(lookups(hash), turn.InFlight{Seen: true, Approved: true})); !reflect.DeepEqual(got, userInA) {
		t.Errorf("a ! command with the token = %+v, want %+v", got, userInA)
	}
	e.Procs, e.Panes = notRead[[]snapshot.Proc](t, "the process table"), notRead[[]tmux.Pane](t, "tmux's panes")
	if got := decide(t, e, withCalls(lookups(hash), turn.InFlight{Seen: true, Calls: 1})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("the token beside a call in flight = %+v, want %+v", got, agentInA)
	}
}

// tokenOfA is a token for agentA, and the hash its row holds.
func tokenOfA(t *testing.T) (string, [32]byte) {
	t.Helper()
	tok, hash, err := caller.Issue(string(agentA), bytes.NewReader(bytes.Repeat([]byte{7}, caller.SecretBytes)))
	if err != nil {
		t.Fatal(err)
	}
	return tok, hash
}

// quiet is what wispd knows of agentA when a ! command would be yours.
var quiet = turn.InFlight{Seen: true, Approved: true}

// A caller is you only when its parents are a shell and, above it, the
// agent's own Claude, directly (7b.40 ruling (a)). A job the agent's call
// left behind (nohup ... &), handed to launchd once the call's shell
// exited, holds the agent's token and is the agent's; with no token, the
// walk reaches no pane, so only the token could name an agent at all.
func TestAJobLeftBehindIsTheAgents(t *testing.T) {
	tok, hash := tokenOfA(t)
	procs := append(chain(100, "-zsh", "claude"),
		snapshot.Proc{PID: 300, PPID: 1, Args: "sh -c sleep 2; wisp remove other"},
		snapshot.Proc{PID: 301, PPID: 300, Args: "wisp remove other"})
	e := evidence(procs)
	e.Token = caller.ClaimOf(tok)
	if got := decide(t, e, withCalls(lookups(hash), quiet)); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("a job left behind with the token = %+v, want %+v", got, agentInA)
	}
}

// What runs a wisp command under Claude, other than a shell Claude
// started, is the agent's: an MCP server's child, a nested claude -p's
// command, wisp run by Claude with no shell, and a shell under a shell.
func TestOnlyAShellOfTheAgentsOwnClaudeIsYours(t *testing.T) {
	tok, hash := tokenOfA(t)
	for name, procs := range map[string][]snapshot.Proc{
		"an MCP server's child": chain(100, "-zsh", "claude", "node /opt/mcp/server.js", "/bin/sh -c wisp title x", "wisp title x"),
		"a nested claude -p's":  chain(100, "-zsh", "claude", "/bin/zsh -c claude -p go", "claude -p go", "/bin/zsh -c wisp title x", "wisp title x"),
		"no shell":              chain(100, "-zsh", "claude", "wisp title x"),
		"a subshell":            chain(100, "-zsh", "claude", "/bin/zsh -c (wisp title x) &", "/bin/zsh -c (wisp title x) &", "wisp title x"),
		"a node under Claude":   chain(100, "-zsh", "claude", "node x.js", "wisp title x"),
	} {
		for _, token := range []bool{false, true} {
			e := evidence(procs)
			if token {
				e.Token = caller.ClaimOf(tok)
			}
			if got := decide(t, e, withCalls(lookups(hash), quiet)); !reflect.DeepEqual(got, agentInA) {
				t.Errorf("%s (token %v) = %+v, want %+v", name, token, got, agentInA)
			}
		}
	}
}

// A ! command's shell starts after every call wispd heard began or ended
// (InFlight.Since). A shell that started before is one a call ran: a
// background job's (run_in_background, Ctrl+B, Monitor), one that lived
// on past its call's end or kill, or a long-lived one Claude started (an
// MCP server's). ps gives the start to the second, so the shell must
// start in a later second than Since.
func TestAShellThatStartedBeforeTheLastCallIsTheAgents(t *testing.T) {
	for _, c := range []struct {
		since time.Time
		want  actor.Actor
	}{
		{shellStart.Add(-time.Nanosecond), userInA},
		{shellStart, agentInA},
		{shellStart.Add(500 * time.Millisecond), agentInA},
		{shellStart.Add(time.Hour), agentInA},
	} {
		f := quiet
		f.Since = c.since
		if got := decide(t, evidence(bang), withCalls(lookups([32]byte{}), f)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("a shell started at %s, the last call at %s = %+v, want %+v", shellStart, c.since, got, c.want)
		}
	}
	e := evidence(bang)
	e.StartOf = func(int) (time.Time, error) { return time.Time{}, errors.New("ps: no such process") }
	got, err := caller.Decide(e, withCalls(lookups([32]byte{}), quiet))
	if !reflect.DeepEqual(got, agentInA) || err == nil {
		t.Errorf("with the shell's start unread, Decide = %+v, %v; want %+v and the error", got, err, agentInA)
	}
}

// While wispd holds a hook it hasn't applied (one spooled, or a router
// call it is still recording), the calls in flight may be missing one: a
// caller in the agent's tree is the agent (7b.40 ruling (d)).
func TestUnappliedHooksKeepTheAgent(t *testing.T) {
	l := withCalls(lookups([32]byte{}), quiet)
	l.Unapplied = func() (bool, error) { return true, nil }
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("with a hook unapplied, Decide = %+v, want %+v", got, agentInA)
	}
	l.Unapplied = func() (bool, error) { return false, errors.New("reading the spool: permission denied") }
	got, err := caller.Decide(evidence(bang), l)
	if !reflect.DeepEqual(got, agentInA) || err == nil {
		t.Errorf("with the spool unread, Decide = %+v, %v; want %+v and the error", got, err, agentInA)
	}
	l.Unapplied = nil
	if got := decide(t, evidence(bang), l); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("with no spool to read, Decide = %+v, want %+v", got, agentInA)
	}
}

// Every signal only restricts: calls in flight that can't be read keep
// the agent, and say why; so does a decider with no calls to read (the
// CLI's), and AI_AGENT with no harness between the caller and its pane,
// which isn't in the agent's tree.
func TestCallsInFlightOnlyEverMakeTheUser(t *testing.T) {
	l := withCalls(lookups([32]byte{}), quiet)
	l.CallsInFlight = func(string) (turn.InFlight, error) { return turn.InFlight{}, errors.New("database is locked") }
	got, err := caller.Decide(evidence(bang), l)
	if !reflect.DeepEqual(got, agentInA) || err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Errorf("with calls that can't be read, Decide = %+v, %v; want %+v and the error", got, err, agentInA)
	}
	if got := decide(t, evidence(bang), lookups([32]byte{})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("with no calls to read, Decide = %+v, want %+v", got, agentInA)
	}
	e := evidence(chain(100, "-zsh", "wisp title x"))
	e.AIAgent = true
	if got := decide(t, e, withCalls(lookups([32]byte{}), turn.InFlight{Seen: true, Approved: true})); !reflect.DeepEqual(got, agentInA) {
		t.Errorf("AI_AGENT outside a harness = %+v, want %+v", got, agentInA)
	}
}
