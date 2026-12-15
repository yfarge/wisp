// Package actor is who is running a command: the user, an agent, or wispd
// itself. It holds an agent token's text too: Issue makes
// wa1.<agent-id>.<secret>, Parse reads it, and HeldToken carries one an
// env file holds as its agent id and its secret's hash. WithoutAgentVars
// runs a command line without an agent's variables.
package actor

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Actor is who did something: Kind "user", "agent" or "system". When the
// command ran in a pane of a wisp session, TaskID is that session's task
// (its qid) and Task its name (the session's tmux_name), and Pane is the
// pane's id (@ws_pane), when wisp tagged it. AgentID is an agent's qid,
// when wisp knows which agent it is. Scope is what an agent may act on; it
// is never stored.
type Actor struct {
	Kind, Task, TaskID, Pane string
	AgentID                  string
	Scope                    Scope `json:"-"`
}

// Actor kinds. System is wispd acting on its own, for its chores.
const (
	User   = "user"
	Agent  = "agent"
	System = "system"
)

// The environment variables that mark a process as an agent's.
const (
	// EnvClaudeCode is set by Claude Code in the shells it runs, its IDE
	// terminals included: alone it is no evidence of an agent.
	EnvClaudeCode = "CLAUDECODE"
	// EnvAIAgent is set by agent harnesses in the commands they run, to
	// the harness's name.
	EnvAIAgent = "AI_AGENT"
	// EnvToken holds an agent's token (wire.EnvAgent).
	EnvToken = "WISP_AGENT"
)

// AgentVars are EnvClaudeCode, EnvAIAgent and EnvToken. What wisp starts
// for you (tmux's windows, the picker, prefix + N, a resumed run) runs
// without them.
func AgentVars() []string { return []string{EnvClaudeCode, EnvAIAgent, EnvToken} }

// WithoutAgentVars is a shell command line that runs line without an
// agent's variables (AgentVars), for what tmux runs for you: a server
// started under an agent hands them to everything it runs.
func WithoutAgentVars(line string) string {
	words := []string{"env"}
	for _, name := range AgentVars() {
		words = append(words, "-u", name)
	}
	return strings.Join(append(words, line), " ")
}

// Scope is the tasks and worktrees an agent may act on: its own task, the
// sub tasks under it, and their worktrees. Both hold ids. Every caller
// names a target's task, so only the outside_scope condition reads
// Worktrees, and only for a target that names a worktree and no task.
type Scope struct{ Tasks, Worktrees []string }

// HasTask reports whether the task id is in the scope.
func (s Scope) HasTask(id string) bool { return slices.Contains(s.Tasks, id) }

// HasWorktree reports whether the worktree id is in the scope.
func (s Scope) HasWorktree(id string) bool { return slices.Contains(s.Worktrees, id) }

// ctxKey is the context key the actor travels under.
type ctxKey struct{}

// With returns ctx carrying a as the caller, scope included, so a domain
// service called deep inside a workflow checks the policy as a.
func With(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// WithDecider returns ctx carrying decide, which decides the caller: the
// first From runs it, and every later From gets what it decided. So the
// caller is decided only when something asks, and once. wispd's edge puts
// one on every request: a read that never authorizes doesn't pay for it.
func WithDecider(ctx context.Context, decide func() Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, &decider{decide: decide})
}

// decider is a caller decided on first use.
type decider struct {
	once   sync.Once
	decide func() Actor
	a      Actor
}

// From is the caller ctx carries, and whether it carries one; a decider's
// caller is decided now if it hasn't been.
func From(ctx context.Context) (Actor, bool) {
	switch v := ctx.Value(ctxKey{}).(type) {
	case Actor:
		return v, true
	case *decider:
		v.once.Do(func() { v.a = v.decide() })
		return v.a, true
	}
	return Actor{}, false
}
