package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/conversation"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// changeOf is the task a request's ref names, for a command that changes
// it (task.ResolveChange), as the caller: an empty ref is the task of the
// caller's folder (the Wisp-Cwd header), else of its tmux session. The
// config is read for the request, its warnings are the lines to say
// first, which a refusal says too. A failure is answered, and ok is false.
func (d Deps) changeOf(w http.ResponseWriter, r *http.Request, name string, in any, ref *string) (t task.Target, lines []wire.Line, ok bool) {
	t, _, lines, ok = d.changeOfConfig(w, r, name, in, ref)
	return t, lines, ok
}

// changeOfConfig is changeOf, with the config it read.
func (d Deps) changeOfConfig(w http.ResponseWriter, r *http.Request, name string, in any, ref *string) (t task.Target, cfg compose.Config, lines []wire.Line, ok bool) {
	if err := json.NewDecoder(r.Body).Decode(in); err != nil {
		d.reply(w, nil, errs.New(errs.Usage, "reading the %s: %v", name, err))
		return t, cfg, nil, false
	}
	if cfg, lines, ok = d.requestConfig(w); !ok {
		return t, cfg, nil, false
	}
	session := ""
	if ev, found := caller.FromContext(r.Context()); found && *ref == "" && ev.TmuxPane != "" && d.Session != nil {
		session = d.Session(ev.TmuxSocket, ev.TmuxPane)
	}
	t, err := task.ResolveChange(d.Store, cfg.Task.TasksDir, *ref, r.Header.Get(wire.HeaderCwd), session)
	if err != nil {
		d.replyAfter(w, lines, err)
		return t, cfg, nil, false
	}
	return t, cfg, lines, true
}

// requestConfig reads the config for a request; its warnings are the
// lines to say first. A failure is answered, and ok is false.
func (d Deps) requestConfig(w http.ResponseWriter) (cfg compose.Config, lines []wire.Line, ok bool) {
	cfg, warnings, err := d.loadConfig()
	if err != nil {
		d.reply(w, nil, err)
		return cfg, nil, false
	}
	return cfg, configLines(warnings), true
}

// loadConfig is LoadConfig, or an internal error when this wispd reads no
// config.
func (d Deps) loadConfig() (cfg compose.Config, warnings []string, err error) {
	if d.LoadConfig == nil {
		return cfg, nil, errs.New(errs.Internal, "this wispd reads no config")
	}
	return d.LoadConfig()
}

// aboutTask is POST /v1/tasks/about, wisp about: it sets the outcome line
// of the task the request names, or clears it, when task/set-about lets
// the caller (an agent sets only its own task's and its sub tasks'), and
// records who did.
func (d Deps) aboutTask(w http.ResponseWriter, r *http.Request) {
	var in wire.About
	t, lines, ok := d.changeOf(w, r, "outcome line", &in, &in.Ref)
	if !ok {
		return
	}
	if !in.Clear && in.Text == "" {
		d.replyAfter(w, lines, errs.New(errs.Usage, "give the outcome line, or --clear"))
		return
	}
	if err := check.Check(r.Context(), "task", "set-about", check.Facts{Task: string(t.Task.ID)}); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	text := in.Text
	if in.Clear {
		text = ""
	}
	if err := task.SetAbout(d.Store, t.Task.ID, text); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	by, _ := actor.From(r.Context())
	d.record(eventlog.Event{Kind: eventlog.AboutSet, Actor: by, Task: t.Task.Name, TaskID: t.Task.ID.Qid(),
		Detail: map[string]any{"about": text}}, &lines)
	d.wake()
	if text == "" {
		lines = append(lines, lineOn(fmt.Sprintf("wisp: %s has no outcome line now", t.Task.Name), true))
	} else {
		lines = append(lines, lineOn(fmt.Sprintf("wisp: %s: %s", t.Task.Name, text), true))
	}
	d.reply(w, wire.Said{Lines: lines}, nil)
}

// record writes e to the event log. A failure is a warning line, not a
// failure of the command: the change is made.
func (d Deps) record(e eventlog.Event, lines *[]wire.Line) {
	if err := eventlog.Record(d.Store.DB, e); err != nil {
		*lines = append(*lines, lineOn(fmt.Sprintf("wisp: warning: recording %s for %s: %v", e.Kind, e.Task, err), false))
	}
}

// doneTask is POST /v1/tasks/done, wisp done: it marks the task the
// request names as ready to remove, with the reason, or clears the mark,
// when task/done lets the caller. Only a whole task is marked. Clearing a
// task that isn't marked changes and records nothing. The mark and its
// event are one change.
func (d Deps) doneTask(w http.ResponseWriter, r *http.Request) {
	var in wire.Done
	t, lines, ok := d.changeOf(w, r, "done mark", &in, &in.Ref)
	if !ok {
		return
	}
	if !in.Clear && in.Reason == "" {
		d.replyAfter(w, lines, errs.New(errs.Usage, "give the reason, or --clear"))
		return
	}
	if t.Worktree != nil {
		d.replyAfter(w, lines, errs.New(errs.Usage, "a task is marked whole; wisp done <task> \"<reason>\" marks it"))
		return
	}
	by, _ := actor.From(r.Context())
	if err := check.Check(r.Context(), "task", "done", check.Facts{Task: string(t.Task.ID)}); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	if in.Clear && t.Task.DoneReason == "" {
		d.reply(w, wire.Said{Lines: append(lines, lineOn(fmt.Sprintf("wisp: %s wasn't marked ready to remove", t.Task.Name), true))}, nil)
		return
	}
	reason := in.Reason
	kind := eventlog.DoneMarked
	var detail map[string]any
	if in.Clear {
		reason, kind = "", eventlog.DoneCleared
	} else {
		detail = map[string]any{"reason": reason}
	}
	if err := d.markDone(t.Task, reason, eventlog.Event{Kind: kind, Task: t.Task.Name, TaskID: t.Task.ID.Qid(), Actor: by, Detail: detail}); err != nil {
		d.replyAfter(w, lines, err)
		return
	}
	d.wake()
	say := fmt.Sprintf("wisp: %s is ready to remove: %s; the user removes it (x in the picker, or wisp remove %s)", t.Task.Name, reason, t.Task.Name)
	if in.Clear {
		say = fmt.Sprintf("wisp: %s is no longer marked ready to remove", t.Task.Name)
	}
	d.reply(w, wire.Said{Lines: append(lines, lineOn(say, true))}, nil)
}

// markDone sets t's done mark to reason, empty to clear, and records e,
// in one transaction.
func (d Deps) markDone(t *task.Task, reason string, e eventlog.Event) error {
	tx, err := d.Store.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := task.SetDone(tx, t.ID, reason, time.Time{}); err != nil {
		return err
	}
	if err := eventlog.Record(tx, e); err != nil {
		return errs.New(errs.Internal, "recording %s for %s: %w", e.Kind, t.Name, err)
	}
	return tx.Commit()
}

// agentTitle is POST /v1/agents/title, wisp title: it asks for the name
// of the conversation of the open agent in the caller's pane, which
// goes out with the user's next message. The pane is the caller's as the
// edge decided it, never one the request names. You and an agent may
// both name a conversation. A caller in no wisp pane, or in a pane with
// no open agent, has none to name, and a pane whose agent has no
// conversation yet says that.
func (d Deps) agentTitle(w http.ResponseWriter, r *http.Request) {
	var in wire.Title
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" {
		d.reply(w, nil, errs.UsageText(`usage: wisp title "<name>"`))
		return
	}
	a, _ := actor.From(r.Context())
	if a.Pane == "" {
		d.reply(w, nil, errs.New(errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one"))
		return
	}
	if err := conversation.AskTitle(d.Store, pane.ID(a.Pane), in.Name); err != nil {
		if errors.Is(err, conversation.ErrNoConversation) {
			err = errs.New(errs.NotFound, "wisp title names the conversation of this pane's agent, which has none yet")
		}
		d.reply(w, nil, err)
		return
	}
	d.wake()
	d.reply(w, wire.Said{Lines: []wire.Line{lineOn(fmt.Sprintf("wisp: this conversation is named %q from the user's next message", in.Name), true)}}, nil)
}
