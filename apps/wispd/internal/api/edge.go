package api

import (
	"errors"
	"fmt"
	"net/http"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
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

// lookups are caller.Decide's store reads. wispd only reads tmux's tags:
// a pane tag that names no row is no pane (the CLI re-tags it).
func (d Deps) lookups() agentcaller.Lookups {
	return agentcaller.Lookups{
		AgentByID: func(id agent.ID) (agent.Agent, bool, error) { return agent.ByID(d.Store.DB, id) },
		OpenAgentInPane: func(paneID string) (agent.ID, bool, error) {
			return agent.Current(d.Store, pane.ID(paneID))
		},
		PaneOf: d.paneOf,
	}
}

// paneOf reads a pane's tags as its pane's id and its task's id and name:
// "" for each it can't name. A session tag names a task only while the
// task is there.
func (d Deps) paneOf(_, wsPane, wsSession string) (paneID, taskID, name string, err error) {
	id, err := pane.ResolveTag(d.Store.DB, wsPane)
	if err != nil {
		err = fmt.Errorf("reading the pane: %w", err)
	}
	t, terr := sessionTask(d, wsSession)
	if terr != nil || t == "" {
		return string(id), "", "", errors.Join(err, terr)
	}
	s, serr := session.Get(d.Store, t.Qid())
	if serr != nil {
		err = errors.Join(err, fmt.Errorf("reading the task's session: %w", serr)) // the task without its name
	}
	return string(id), string(t), s.Name, err
}

// sessionTask is the task a session tag names, "" for none: no tag, a tag
// that isn't a task's, or a task that's gone.
func sessionTask(d Deps, tag string) (task.ID, error) {
	sid, err := session.ResolveTag(d.Store.DB, tag)
	if err != nil {
		return "", fmt.Errorf("reading the session's task: %w", err)
	}
	if sid == "" {
		return "", nil
	}
	id, err := task.ParseID(string(sid))
	if err != nil {
		return "", nil // a tag that isn't a task's names none
	}
	ok, err := task.Exists(d.Store.DB, id)
	if err != nil {
		return "", fmt.Errorf("reading the session's task: %w", err)
	}
	if !ok {
		return "", nil
	}
	return id, nil
}

// logf is Logf, or nothing when there's none.
func (d Deps) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}
