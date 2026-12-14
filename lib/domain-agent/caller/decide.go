package caller

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/harness"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/tmux"
)

// Evidence is what is known about a caller: its process, what it sent,
// and readers for the process table, tmux's panes and a process's start.
// Decide reads Procs and Panes, each at most once, when the caller sent
// no token, and, with a token, only to tell a command you typed with !
// in Claude (the last rule); it reads StartOf only for that rule.
type Evidence struct {
	Self       int                             // the calling process
	Procs      func() ([]snapshot.Proc, error) // the process table, with args
	Panes      func() ([]tmux.Pane, error)     // every pane on the server, with #{pane_pid} and wisp's tags
	Token      TokenClaim
	AIAgent    bool   // AI_AGENT was set
	TmuxPane   string // a hint only: the pane the caller says it is in
	TmuxSocket string // the server TmuxPane is a pane of; "" when not known
	// StartOf is when a process started, as ps gives it: to the second.
	StartOf func(pid int) (time.Time, error)
}

// Lookups are the store reads Decide needs; wispd and the CLI pass the
// same ones. PaneOf reads a tmux pane's @ws_pane and @ws_session tags as
// the pane's id and its task's id and name: "" for each it can't name.
//
// CallsInFlight reads an agent's calls in flight, of every tool
// (turn.CallsInFlight), and Unapplied whether wispd holds hooks it hasn't
// applied: envelopes in the spool, or router requests under way. With
// either nil, as in the CLI, a caller in an agent's tree is the agent.
type Lookups struct {
	AgentByID       func(id agent.ID) (agent.Agent, bool, error)
	OpenAgentInPane func(paneID string) (agent.ID, bool, error)
	PaneOf          func(tmuxPane, wsPane, wsSession string) (paneID, taskID, taskName string, err error)
	CallsInFlight   func(agentID string) (turn.InFlight, error)
	Unapplied       func() (bool, error)
}

// Decide is who is calling: you, or an agent and which one. It returns
// the caller with no scope; the edge adds subtasks.Scope.
//
//   - A token that matches its agent's stored hash names that agent, with
//     its pane and task, while the agent is open.
//   - Otherwise the caller is an agent when it sent a token (a token that
//     matches nothing, or names an agent that has ended, names no task), when AI_AGENT was set, or when a
//     process a harness adapter recognises runs between it and its pane's
//     first process (#{pane_pid}), both included. With no pane there is no
//     parent to count. An agent's pane is that pane, never TmuxPane, and
//     its task is the pane's session's.
//   - A caller the process table doesn't list, read because panes are
//     listed, has gone: it is an agent with no task. That only restricts:
//     a client is alive mid-request.
//   - Anyone else is you, with the task and pane of TmuxPane's tags when
//     TmuxPane is a pane of the server Panes lists.
//   - A caller in an agent's tree, the agent named by its token or by the
//     harness between it and its pane, is you, in the agent's pane and
//     task, when it is a command you typed with ! (Decision 37, F16, the
//     7b.40 ruling), and only when all of these hold: (a) its parent is a
//     shell run with -c whose parent is the agent's own harness process,
//     with no other harness between it and the agent's pane, and the shell
//     started after the agent's latest call began or ended
//     (InFlight.Since, StartOf, to the second); (b) wispd has heard the
//     agent's calls (InFlight.Seen) and none of any tool is in flight
//     unapproved; (c) none ran in the background; (d) nothing is left to
//     apply (Unapplied); (e) each call in flight was approved by a prompt
//     that matched it alone, none in flight counting. That rule comes
//     last, after the token and after the pane, and any read it can't
//     make keeps the agent: AI_AGENT with no harness on the way does too.
//
// When a read fails, Decide still returns the caller as it decided it
// without that read, and an error saying what failed. A process table
// that can't be read leaves the parent signal out, and tmux failing
// leaves no pane, so no parent signal either: a caller whose only
// evidence is a harness parent that can't be checked is the user. A token
// and AI_AGENT need neither read, so they still make an agent.
func Decide(e Evidence, l Lookups) (actor.Actor, error) {
	e.Procs, e.Panes = once(e.Procs), once(e.Panes)
	if e.Token.Sent {
		a, err := byToken(e.Token, l)
		return yours(a, err, e, l)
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
		if !harnessed {
			return a, errors.Join(err, lookErr) // no harness on the way: not in the agent's tree
		}
		return yours(a, errors.Join(err, lookErr), e, l)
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

// yours is a, an agent Decide found, or you when the caller is a command
// you typed with ! in the agent's Claude (Decision 37, the 7b.40 ruling).
// All of these must hold, each read only once those before it hold:
//
//   - wispd has heard the agent's calls since its Claude last started or
//     resumed a conversation (InFlight.Seen), none ran in the background,
//     and every call of any tool in flight had a permission prompt that
//     matched it;
//   - wispd holds no hook it hasn't applied (Lookups.Unapplied): one
//     spooled, or a router call it is still recording;
//   - the caller's parent is a shell run with -c, and that shell's parent
//     is the agent's own Claude: a harness process whose ancestors reach
//     the agent's pane with no other harness on the way (typedIn). A job
//     handed to launchd, a command of an MCP server, of a nested claude -p
//     or of a subshell fails;
//   - that shell started, to the second, after the latest of the agent's
//     calls began or ended (InFlight.Since): a shell a call ran, a
//     background job's or one that outlived its call, started before.
//
// Anything it can't read keeps the agent, with the error added to err.
func yours(a actor.Actor, err error, e Evidence, l Lookups) (actor.Actor, error) {
	if a.Kind != actor.Agent || a.AgentID == "" || a.Pane == "" || l.CallsInFlight == nil || l.Unapplied == nil || e.StartOf == nil {
		return a, err
	}
	f, readErr := l.CallsInFlight(a.AgentID)
	if readErr != nil {
		return a, errors.Join(err, fmt.Errorf("reading the agent's calls in flight: %w", readErr))
	}
	if !f.Seen || f.Background || (f.Calls > 0 && !f.Approved) {
		return a, err
	}
	pending, readErr := l.Unapplied()
	if readErr != nil {
		return a, errors.Join(err, fmt.Errorf("reading the hooks wispd hasn't applied: %w", readErr))
	}
	if pending {
		return a, err
	}
	shell, readErr := typedIn(e, a.Pane, l)
	if readErr != nil {
		return a, errors.Join(err, readErr)
	}
	if shell == 0 {
		return a, err
	}
	started, readErr := e.StartOf(shell)
	if readErr != nil {
		return a, errors.Join(err, fmt.Errorf("reading when the caller's shell started: %w", readErr))
	}
	if !started.Truncate(time.Second).After(f.Since) {
		return a, err
	}
	return actor.Actor{Kind: actor.User, Task: a.Task, TaskID: a.TaskID, Pane: a.Pane}, err
}

// typedIn is the pid of the shell a ! command runs in: the caller's
// parent, a shell run with -c, whose parent is the agent's own Claude, a
// process a harness adapter recognises whose ancestors reach the agent's
// pane (paneID) with no other harness among them. It is 0 when the caller
// isn't one.
func typedIn(e Evidence, paneID string, l Lookups) (int, error) {
	panes, err := e.Panes()
	if errors.Is(err, tmux.ErrNoServer) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("reading the acting pane: %w", err)
	}
	procs, err := e.Procs()
	if err != nil {
		return 0, fmt.Errorf("reading this process's parents: %w", err)
	}
	byPID := make(map[int]snapshot.Proc, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	self, ok := byPID[e.Self]
	if !ok || e.Self <= 1 {
		return 0, nil
	}
	shell, ok := byPID[self.PPID]
	if !ok || self.PPID <= 1 || !isShell(strings.Fields(shell.Args)) {
		return 0, nil
	}
	harness, ok := byPID[shell.PPID]
	if !ok || shell.PPID <= 1 || !recognised(strings.Fields(harness.Args)) {
		return 0, nil
	}
	for pid, i := harness.PID, 0; pid > 1 && i < 64; i++ {
		p, ok := byPID[pid]
		if !ok {
			return 0, nil
		}
		if pid != harness.PID && recognised(strings.Fields(p.Args)) {
			return 0, nil // a harness under another: not the agent's own
		}
		for _, pane := range panes {
			if pane.PID != pid {
				continue
			}
			got, _, _, err := l.PaneOf(pane.ID, pane.WsPane, pane.WsSession)
			if err != nil {
				return 0, fmt.Errorf("reading the acting pane's task: %w", err)
			}
			if got != paneID {
				return 0, nil
			}
			return shell.PID, nil
		}
		pid = p.PPID
	}
	return 0, nil
}

// shells are the shells a harness runs a command in.
var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "mksh": true}

// isShell reports whether a process is a shell running a command it was
// given (-c, alone or among other one-letter flags), as Claude runs its
// Bash calls and ! commands: never an interactive or login shell, nor a
// script.
func isShell(args []string) bool {
	if len(args) < 2 || !shells[filepath.Base(strings.TrimPrefix(args[0], "-"))] {
		return false
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") {
			return false // past the flags: -c comes before the command
		}
		if strings.Contains(a, "c") {
			return true
		}
	}
	return false
}

// once is read, read at most once.
func once[T any](read func() (T, error)) func() (T, error) {
	if read == nil {
		return func() (T, error) {
			var zero T
			return zero, errors.New("not given")
		}
	}
	var (
		done bool
		v    T
		err  error
	)
	return func() (T, error) {
		if !done {
			v, err = read()
			done = true
		}
		return v, err
	}
}

// errGone is ownPane's when the process table doesn't list the caller:
// it has gone, and Decide makes it an agent with no task.
var errGone = errors.New("the caller has gone")

// ownPane walks up from the caller to the nearest pane's first process,
// and reports the pane (nil for none) and whether a harness runs on the
// way. The walk stops at pid 1, a pid ps didn't list, or after 64 parents.
// With no pane listed, ps isn't read. A caller ps doesn't list is errGone.
func ownPane(e Evidence, panes []tmux.Pane) (*tmux.Pane, bool, error) {
	if len(panes) == 0 {
		return nil, false, nil
	}
	procs, err := e.Procs()
	if err != nil {
		return nil, false, fmt.Errorf("reading this process's parents: %w", err)
	}
	byPID := make(map[int]snapshot.Proc, len(procs))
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
		harnessed = harnessed || recognised(strings.Fields(p.Args))
		for j := range panes {
			if panes[j].PID == pid {
				return &panes[j], harnessed, nil
			}
		}
		pid = p.PPID
	}
	return nil, false, nil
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
