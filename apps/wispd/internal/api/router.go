package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/errs"
	"wisp/lib/domain-repo/permissions"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// maxRouterBytes bounds a router call. Its input carries the call's
// tool_input in full, which the rules may read: a Write's content
// included.
const maxRouterBytes = 32 << 20

// router is POST /v1/router: the hook router (wisp _hook) asks which
// repos a tool call is about, and wispd answers with the call's task and,
// for each repo, its matching hooks, its settings' error, and on
// PreToolUse its permission rules' decision (permissions.Route). The
// router runs the hooks itself. A call outside any task is about no repo.
//
// It never decides who is calling: the router can't wait for ps and tmux
// (F8). A call's PreToolUse and PostToolUse, of any tool, begin and end it
// in the calls in flight of the agent open in the router's pane, before
// wispd answers, so the call never runs unrecorded (Decision 37, the
// 7b.40 ruling, hooks.RouterCall): that reads the one pane the request
// names. A call it can't record is answered with an error, so the router
// asks you; with no hooks wired, every call is. Routing counts the
// requests under way. Of the call only what names it is stored
// (wire.RouterToolCall), and nothing is logged.
func (d Deps) router(w http.ResponseWriter, r *http.Request) {
	if d.Routing != nil {
		d.Routing.Add(1)
		defer d.Routing.Add(-1)
	}
	var call wire.RouterCall
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRouterBytes)).Decode(&call); err != nil {
		write(w, nil, errs.New(errs.Usage, "the request's body isn't a router call: %v", err))
		return
	}
	if !bytes.HasPrefix(bytes.TrimSpace(call.Input), []byte("{")) {
		write(w, nil, errs.New(errs.Usage, "the router call's input isn't a JSON object"))
		return
	}
	if d.Hooks == nil {
		write(w, nil, errs.New(errs.Internal, "wispd records no calls in flight"))
		return
	}
	ev, _ := caller.FromContext(r.Context())
	if err := d.Hooks.RouterCall(context.WithoutCancel(r.Context()), call.Event, call.Input, ev.TmuxPane, ev.TmuxSocket); err != nil {
		if errs.CodeOf(err) != errs.Usage {
			d.logf("router: recording a %s call in flight: %v", call.Event, err)
			err = errs.New(errs.Internal, "recording the call in flight: %w", err)
		}
		d.reply(w, nil, err)
		return
	}
	ans := wire.RouterAnswer{Repos: []wire.RouterRepo{}}
	if !permissions.MayTarget(call.Event, call.Input) || call.Cwd == "" {
		write(w, ans, nil)
		return
	}
	t, err := task.Current(d.Store.DB, call.Cwd)
	if errors.Is(err, task.ErrNotInTask) {
		write(w, ans, nil)
		return
	}
	if err != nil {
		d.logf("router: finding the task of a %s call: %v", call.Event, err)
		d.reply(w, nil, errs.New(errs.Internal, "finding the call's task: %w", err))
		return
	}
	members, err := task.Members(d.Store, t.ID)
	if err != nil {
		d.logf("router: reading the worktrees of %s: %v", t.Name, err)
		d.reply(w, nil, errs.New(errs.Internal, "reading the task's worktrees: %w", err))
		return
	}
	var repos []permissions.RepoDir
	for _, m := range members {
		if m.Path != "" {
			repos = append(repos, permissions.RepoDir{Name: m.RepoName, Dir: m.Path})
		}
	}
	ans.Task = t.Name
	for _, rp := range permissions.Route(call.Event, call.Input, repos, permissions.ReadSettings) {
		ans.Repos = append(ans.Repos, wire.NewRouterRepo(rp.Name, rp.Dir, rp.Hooks, rp.Error, rp.Decision, rp.Rule))
	}
	write(w, ans, nil)
}
