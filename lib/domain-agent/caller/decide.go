package caller

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/harness"
	"wisp/lib/gateway/tmux"
)

// Evidence is what is known about a caller: its process, what it sent,
// and readers for the process table and tmux's panes. Decide reads Procs
// and Panes only when the caller sent no token, so a caller with one costs
// no ps.
type Evidence struct {
	Self       int                         // the calling process
	Procs      func() ([]proc.Proc, error) // the process table, with args
	Panes      func() ([]tmux.Pane, error) // every pane on the server, with #{pane_pid} and wisp's tags
	Token      TokenClaim
	AIAgent    bool   // AI_AGENT was set
	TmuxPane   string // a hint only: the pane the caller says it is in
	TmuxSocket string // the server TmuxPane is a pane of; "" when not known
}

// Lookups are the store reads Decide needs; wispd and the CLI pass the
// same ones. PaneOf reads a tmux pane's @ws_pane and @ws_session tags as
// the pane's id and its task's id and name: "" for each it can't name.
type Lookups struct {
	AgentByID       func(id agent.ID) (agent.Agent, bool, error)
	OpenAgentInPane func(paneID string) (agent.ID, bool, error)
	PaneOf          func(tmuxPane, wsPane, wsSession string) (paneID, taskID, taskName string, err error)
}

// Decide is who is calling: you, or an agent and which one. It returns
// the caller with no scope; the edge adds subtasks.Scope.
//
//   - A token that matches its agent's stored hash names that agent, with
//     its pane and task, while the agent is open.
//   - Otherwise the caller is an agent when it sent a token (a token that
//     matches nothing, or names an agent that has ended, names no task),
//     when AI_AGENT was set, or when a process a harness adapter
//     recognises runs between it and its pane's first process
//     (#{pane_pid}), both included. With no pane on the way (a Claude in
//     another tmux server, a plain terminal or an IDE) the walk goes on
//     to pid 1, and a harness anywhere on it counts. An agent's pane is
//     the pane on the way, never TmuxPane, and its task is the pane's
//     session's; with none it has no task.
//   - A caller the process table doesn't list has gone: it is an agent
//     with no task. That only restricts: a client is alive mid-request.
//   - Anyone else is you, with the task and pane of TmuxPane's tags when
//     TmuxPane is a pane of the server Panes lists.
//
// When a read fails, Decide still returns the caller as it decided it
// without that read, and an error saying what failed. A process table
// that can't be read leaves the parent signal out: a caller whose only
// evidence is a harness parent that can't be checked is the user. tmux
// failing leaves no pane, and the walk still goes on to pid 1. A token
// and AI_AGENT need neither read, so they still make an agent.
func Decide(e Evidence, l Lookups) (actor.Actor, error) {
	if e.Token.Sent {
		return byToken(e.Token, l)
	}
	panes, err := e.Panes()
	if errors.Is(err, tmux.ErrNoServer) {
		panes, err = nil, nil
	}
	if err != nil {
		err = fmt.Errorf("reading the acting pane: %w", err)
	}
	own, harnessed, procsErr := ownPane(e, panes)
	err = errors.Join(err, procsErr)
	if errors.Is(procsErr, errGone) {
		return actor.Actor{Kind: actor.Agent}, nil
	}
	if e.AIAgent || harnessed {
		a := actor.Actor{Kind: actor.Agent}
		if own == nil {
			return a, err
		}
		a, lookErr := inPane(a, *own, l)
		return a, errors.Join(err, lookErr)
	}
	a := actor.Actor{Kind: actor.User}
	if hint := hinted(e, panes); hint != nil {
		var lookErr error
		a, lookErr = inPane(a, *hint, l)
		err = errors.Join(err, lookErr)
	}
	return a, err
}

// byToken decides a caller that sent a token: the agent whose row the
// claim's id names, when the claim matches that row's hash and the agent
// is open, and otherwise an agent with no task.
func byToken(claim TokenClaim, l Lookups) (actor.Actor, error) {
	none := actor.Actor{Kind: actor.Agent}
	if !claim.WellFormed {
		return none, nil
	}
	ag, ok, err := l.AgentByID(agent.ID(claim.AgentID))
	if err != nil {
		return none, fmt.Errorf("reading the token's agent: %w", err)
	}
	if !ok || !ag.HasToken || string(ag.ID) != claim.AgentID || !claim.Matches(ag.TokenHash) {
		return none, nil
	}
	// An agent that has ended (its harness quit, or another took its
	// pane) acts on nothing: what still holds its token is a process it
	// left behind.
	if !ag.Open {
		return none, nil
	}
	a := actor.Actor{Kind: actor.Agent, AgentID: string(ag.ID)}
	paneID, taskID, name, err := l.PaneOf("", string(ag.PaneID), string(ag.TaskID))
	a.Pane, a.TaskID, a.Task = paneID, taskID, name
	if err != nil {
		err = fmt.Errorf("reading the token's agent's pane: %w", err)
	}
	return a, err
}

// errGone is ownPane's when the process table doesn't list the caller:
// it has gone, and Decide makes it an agent with no task.
var errGone = errors.New("the caller has gone")

// ownPane walks up from the caller to the nearest pane's first process,
// and reports the pane (nil for none) and whether a harness runs on the
// way. A pane ends the walk; with none on the way it stops at pid 1, a
// pid ps didn't list, or after 64 parents, and a harness anywhere on it
// counts. A caller ps doesn't list is errGone. In tests the walk also
// stops at the test that runs the caller (boundedByTests).
func ownPane(e Evidence, panes []tmux.Pane) (*tmux.Pane, bool, error) {
	procs, err := e.Procs()
	if err != nil {
		return nil, false, fmt.Errorf("reading this process's parents: %w", err)
	}
	byPID := make(map[int]proc.Proc, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	if _, ok := byPID[e.Self]; !ok && e.Self > 1 {
		return nil, false, errGone
	}
	harnessed := false
	for pid, i := e.Self, 0; pid > 1 && i < 64; i++ {
		p, ok := byPID[pid]
		if !ok {
			break
		}
		if boundedByTests != nil && boundedByTests(p) {
			break
		}
		harnessed = harnessed || recognised(strings.Fields(p.Args))
		for j := range panes {
			if panes[j].PID == pid {
				return &panes[j], harnessed, nil
			}
		}
		pid = p.PPID
	}
	return nil, harnessed, nil
}

// boundedByTests reports whether the walk stops at a process, as at a
// pane, because it is the test that runs the caller: in a go test binary,
// that binary's own process; in a test build of wisp (-tags wisptest), a
// go test binary, which go test names <package>.test. A test runs its
// commands as you, even when a Claude runs the tests. The shipped build
// is neither: it is nil there, and the walk never stops at a test.
var boundedByTests = testBound()

// testBound is boundedByTests for this binary.
func testBound() func(proc.Proc) bool {
	switch {
	case testing.Testing():
		self := os.Getpid()
		return func(p proc.Proc) bool { return p.PID == self }
	case testBuild:
		return testBinary
	}
	return nil
}

// testBinary reports whether p is a go test binary, which go test names
// <package>.test.
func testBinary(p proc.Proc) bool {
	args := strings.Fields(p.Args)
	return len(args) > 0 && strings.HasSuffix(filepath.Base(args[0]), ".test")
}

// recognised reports whether some harness adapter recognises a process.
func recognised(args []string) bool {
	for _, a := range harness.Adapters() {
		if a.Recognises(args) {
			return true
		}
	}
	return false
}

// hinted is the pane TmuxPane names, when it is a pane of the server
// panes lists: nil otherwise. A hint that names its server (TmuxSocket)
// counts only for a pane listed with that socket; one that doesn't counts
// for the pane of that id. The CLI and wispd's edge both drop a hint that
// names no server ($TMUX_PANE without $TMUX).
func hinted(e Evidence, panes []tmux.Pane) *tmux.Pane {
	if e.TmuxPane == "" {
		return nil
	}
	for i, p := range panes {
		if p.ID == e.TmuxPane && (e.TmuxSocket == "" || p.Socket == e.TmuxSocket) {
			return &panes[i]
		}
	}
	return nil
}

// inPane fills in a's pane and task from a tmux pane's tags, and an
// agent's id from the pane's open agent.
func inPane(a actor.Actor, p tmux.Pane, l Lookups) (actor.Actor, error) {
	paneID, taskID, name, err := l.PaneOf(p.ID, p.WsPane, p.WsSession)
	a.Pane, a.TaskID, a.Task = paneID, taskID, name
	if err != nil {
		err = fmt.Errorf("reading the acting pane's task: %w", err)
	}
	if a.Kind != actor.Agent || paneID == "" {
		return a, err
	}
	id, ok, openErr := l.OpenAgentInPane(paneID)
	if openErr != nil {
		return a, errors.Join(err, fmt.Errorf("reading the acting pane's agent: %w", openErr))
	}
	if ok {
		a.AgentID = string(id)
	}
	return a, err
}
