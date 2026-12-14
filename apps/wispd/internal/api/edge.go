package api

import (
	"fmt"
	"net/http"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/report"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
)

// edge puts a decider on each request's context (actor.WithDecider): the
// first actor.From, check.Check's included, decides who is calling
// (caller.Decide) from the request's evidence, adds an agent's scope
// (subtasks.Scope), and every later one gets that answer. A read that
// never authorizes reads neither ps nor tmux. Handlers learn who is
// calling from actor.From only.
func edge(d Deps, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev, ok := caller.FromContext(r.Context())
		decide := func() actor.Actor { return d.decide(ev) }
		if !ok {
			// No evidence: no caller wispd can vouch for, so one that may
			// act on nothing. The server always reads some.
			decide = func() actor.Actor { return actor.Actor{Kind: actor.Agent} }
		}
		next.ServeHTTP(w, r.WithContext(actor.WithDecider(r.Context(), decide)))
	})
}

// decide is who sent a request with evidence ev, scope included. Its
// process is the peer at the socket's other end. A pane hint that names
// no tmux server counts for no pane: pane ids repeat across servers, and
// only a pane of wispd's own counts (caller.Decide checks the socket).
// What failed on the way is logged, and the caller is as decided without
// it.
func (d Deps) decide(ev caller.Evidence) actor.Actor {
	hint := ev.TmuxPane
	if ev.TmuxSocket == "" {
		hint = ""
	}
	a, err := agentcaller.Decide(agentcaller.Evidence{
		Self:       ev.Peer.PID,
		Procs:      d.Procs,
		Panes:      d.Panes,
		Token:      ev.Token,
		AIAgent:    ev.AIAgent,
		TmuxPane:   hint,
		TmuxSocket: ev.TmuxSocket,
		StartOf:    d.StartOf,
	}, d.lookups())
	if err != nil {
		d.logf("deciding who called (pid %d, %s): %v", ev.Peer.PID, ev.Token, err)
	}
	if a.Kind != actor.Agent || a.TaskID == "" {
		return a
	}
	id, err := task.ParseID(a.TaskID)
	if err == nil {
		a.Scope, err = subtasks.Scope(d.Store.DB, id)
	}
	if err != nil {
		d.logf("reading the scope of %s's agent: %v", a.Task, err) // an empty scope: it may act on nothing
		a.Scope = actor.Scope{}
	}
	return a
}

// lookups are caller.Decide's store reads. wispd only reads tmux's tags
// (report.PaneOf): a pane tag that names no row is no pane (the CLI
// re-tags it when it registers the pane). An agent's calls in flight are
// as of now (turn.CallsInFlight), and what wispd hasn't applied yet
// (unapplied): they tell a ! command from the agent's.
func (d Deps) lookups() agentcaller.Lookups {
	return agentcaller.Lookups{
		AgentByID: func(id agent.ID) (agent.Agent, bool, error) { return agent.ByID(d.Store.DB, id) },
		OpenAgentInPane: func(paneID string) (agent.ID, bool, error) {
			return agent.Current(d.Store, pane.ID(paneID))
		},
		PaneOf: func(_, wsPane, wsSession string) (string, string, string, error) {
			return report.PaneOf(d.Store.DB, wsPane, wsSession)
		},
		CallsInFlight: func(agentID string) (turn.InFlight, error) {
			return turn.CallsInFlight(d.Store.DB, agentID, d.now())
		},
		Unapplied: d.unapplied,
	}
}

// logf is Logf, or nothing when there's none.
func (d Deps) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

// unapplied reports whether wispd may not have heard every call: a router
// call is being recorded (Routing), or the spool holds an envelope it
// hasn't applied (Spooled). Either not wired counts as unapplied.
func (d Deps) unapplied() (bool, error) {
	if d.Routing == nil || d.Spooled == nil {
		return true, nil
	}
	if d.Routing.Load() > 0 {
		return true, nil
	}
	n, err := d.Spooled()
	if err != nil {
		return true, fmt.Errorf("reading the spool: %w", err)
	}
	return n > 0, nil
}
