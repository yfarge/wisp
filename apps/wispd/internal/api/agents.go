package api

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/harness"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// startAgent is POST /v1/agents, which `wisp agent` asks before it runs an
// agent's command: the user starts the agent of a pane of a wisp task's
// session, on wispd's own tmux server, and gets a token for it. The
// agent starts as agent.Start starts one: a fresh start (startup), or a
// resume when the request names the conversation. Only the token's hash
// is kept, and the token is never logged. An agent may not start one
// (agent/start): an agent's token is for the process wisp starts.
func (d Deps) startAgent(w http.ResponseWriter, r *http.Request) {
	if err := check.Check(r.Context(), "agent", "start", check.Facts{}); err != nil {
		d.reply(w, nil, err)
		return
	}
	var in wire.AgentStart
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "read the agent to start: %v", err))
		return
	}
	if !slices.ContainsFunc(harness.Adapters(), func(a harness.Adapter) bool { return a.Name() == in.Harness }) {
		d.reply(w, nil, errs.New(errs.Usage, "wisp knows no agent harness %q", in.Harness))
		return
	}
	if in.Pane == "" {
		d.reply(w, nil, errs.New(errs.Usage, "name the pane to start the agent in"))
		return
	}
	ev, _ := caller.FromContext(r.Context()) // the edge decided on it: there is some
	paneID, taskID, err := d.wispPane(ev.TmuxSocket, in.Pane)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	source := agent.SourceStartup
	if in.Session != "" {
		source = agent.SourceResume
	}
	id, err := agent.Start(d.Store, paneID, taskID.Qid(), in.Harness, source, in.Session)
	if err != nil {
		d.reply(w, nil, fmt.Errorf("starting the agent of %s: %w", in.Pane, err))
		return
	}
	tok, err := d.issue(id)
	d.reply(w, tok, err)
}

// ownAgent is POST /v1/agents/own: a token for the open agent of the
// caller's own pane, as caller.Decide finds it from the caller's
// processes, never from what the request names. It starts no agent, and
// refuses a caller that sent a token: that caller has its agent's
// already.
func (d Deps) ownAgent(w http.ResponseWriter, r *http.Request) {
	if ev, _ := caller.FromContext(r.Context()); ev.Token.Sent {
		d.reply(w, nil, errs.New(errs.RefusedForAgent, "this caller sent a token: it has its agent's already"))
		return
	}
	a, _ := actor.From(r.Context())
	if a.Kind != actor.Agent || a.Pane == "" || a.AgentID == "" {
		d.reply(w, nil, errs.New(errs.NotFound, "the caller isn't an open agent's process in a wisp task's pane"))
		return
	}
	tok, err := d.issue(agent.ID(a.AgentID))
	d.reply(w, tok, err)
}

// issue gives agent id a new token and keeps its hash; the agent's
// earlier token stops matching.
func (d Deps) issue(id agent.ID) (wire.AgentToken, error) {
	tok, hash, err := agentcaller.Issue(string(id), rand.Reader)
	if err == nil {
		err = agent.SetTokenHash(d.Store.DB, id, hash)
	}
	if err != nil {
		return wire.AgentToken{}, fmt.Errorf("giving agent %s a token: %w", id, err)
	}
	return wire.AgentToken{AgentID: string(id), Token: tok}, nil
}

// wispPane is the pane id and task of tmuxPane, a pane of a wisp task's
// session on wispd's own tmux server, the one socket names. A pane wisp
// hasn't tagged yet (a window wisp has just opened, typed into before
// wisp tagged it) is tagged and registered here, as a hook registers it.
// Any other pane is not_found.
func (d Deps) wispPane(socket, tmuxPane string) (pane.ID, task.ID, error) {
	panes, err := d.Panes()
	if err != nil && !errors.Is(err, tmux.ErrNoServer) {
		return "", "", fmt.Errorf("listing the panes: %w", err)
	}
	var p *tmux.Pane
	for i := range panes {
		if panes[i].ID == tmuxPane {
			p = &panes[i]
		}
	}
	if p == nil || socket == "" || p.Socket != socket {
		return "", "", errs.New(errs.NotFound, "pane %s isn't a pane of wispd's tmux server", tmuxPane)
	}
	taskID, err := sessionTask(d, p.WsSession)
	if err != nil {
		return "", "", err
	}
	notWisp := errs.New(errs.NotFound, "pane %s isn't in a wisp task's session", tmuxPane)
	if taskID == "" {
		return "", "", notWisp
	}
	id, err := pane.ResolveTag(d.Store.DB, p.WsPane)
	if err != nil {
		return "", "", fmt.Errorf("reading pane %s's tag: %w", tmuxPane, err)
	}
	if id == "" && p.WsPane != "" {
		return "", "", notWisp // a tag that names no row: the CLI re-tags it
	}
	if id == "" {
		// Another may tag it at once (wisp's own tagPanes): the first id
		// set is the pane's.
		tag, err := d.TagPane(p.ID, string(qid.NewOf[qid.Pane](time.Now())))
		if err != nil {
			return "", "", fmt.Errorf("tagging pane %s: %w", tmuxPane, err)
		}
		if id, err = pane.ResolveTag(d.Store.DB, tag); err != nil || id == "" {
			return "", "", errors.Join(notWisp, err)
		}
	}
	if err := pane.Register(d.Store, pane.Pane{ID: id, SessionID: taskID.Qid(), TmuxPane: p.ID, Window: p.Window}); err != nil {
		return "", "", fmt.Errorf("registering pane %s: %w", tmuxPane, err)
	}
	return id, taskID, nil
}
