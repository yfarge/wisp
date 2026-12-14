package api

import (
	"net/http"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/wire"
)

// explain is GET /v1/explain/{ref}, wisp explain: the panes ref names,
// each with its status and its 15 latest status events, for a status that
// looks wrong. A tmux pane id (%N) names the live pane there; a display id
// or qid names a pane; anything else is a task (task.Resolve, from the
// caller's Wisp-Cwd), and names every pane of its session, read under the
// config read for the request, whose warnings are said first. ref is the
// rest of the path, decoded, as GET /v1/tasks/{ref} reads it. It only
// reads.
func (d Deps) explain(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimPrefix(r.URL.Path, wire.PathExplain)
	if ref == "" { // wisp explain always sends one
		d.reply(w, nil, errs.New(errs.Usage, "explain names a task, a tmux pane (%%N) or a pane id"))
		return
	}
	// It reads the whole database first, as the command did when it opened
	// the store: a status that looks wrong may be a damaged database, and
	// what explain reads may not run into the damage.
	if err := d.Store.Check(); err != nil {
		d.reply(w, nil, err)
		return
	}
	var panes []*status.Pane
	var lines []wire.Line
	if strings.HasPrefix(ref, "%") {
		p, err := status.ByTmuxPane(d.Store, ref)
		if err != nil {
			d.reply(w, nil, err)
			return
		}
		if p != nil {
			panes = append(panes, p)
		}
	} else {
		// People see a pane's display id: it names the pane as its qid does.
		id, _ := qid.ParseOf[qid.Pane](ref) // not a qid: a display id or a task
		byDisplay, err := pane.ByDisplayID(d.Store.DB, ref)
		if err != nil {
			d.reply(w, nil, err)
			return
		}
		if byDisplay != "" {
			id = byDisplay
		}
		p, err := status.Get(d.Store, id)
		if err != nil {
			d.reply(w, nil, err)
			return
		}
		if p != nil {
			panes = append(panes, p)
		} else {
			cfg, warnings, err := d.loadConfig()
			if err != nil {
				d.reply(w, nil, err)
				return
			}
			lines = configLines(warnings)
			t, err := d.resolveIn(r.Context(), cfg, ref, r.Header.Get(wire.HeaderCwd), "")
			if err != nil {
				d.replyAfter(w, lines, err)
				return
			}
			if panes, err = status.SessionPanes(d.Store, t.Task.ID.Qid()); err != nil {
				d.replyAfter(w, lines, err)
				return
			}
		}
	}
	if len(panes) == 0 {
		d.replyAfter(w, lines, errs.New(errs.NotFound, "no panes recorded for %s", ref))
		return
	}
	out := wire.Explain{Lines: lines, Panes: make([]wire.ExplainPane, 0, len(panes))}
	for _, p := range panes {
		events, err := status.Events(d.Store, p.ID, 15)
		if err != nil {
			d.replyAfter(w, lines, err)
			return
		}
		ep := wire.ExplainPane{ID: p.ID.DisplayID(), TmuxPane: p.TmuxPane, Window: p.Window, Agent: p.Agent,
			Status: status.Describe(p.Status, p.Reason), Since: p.StatusSince, Events: make([]wire.ExplainEvent, 0, len(events))}
		for _, e := range events {
			ep.Events = append(ep.Events, wire.ExplainEvent{At: e.At, Source: e.Source,
				From: status.Describe(e.From, ""), To: status.Describe(e.To, e.Reason)})
		}
		out.Panes = append(out.Panes, ep)
	}
	d.reply(w, out, nil)
}
