package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"wisp/lib/common/errs"
	"wisp/lib/domain-repo/permissions"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/claude"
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
// (F8). Neither the call nor its input is stored or logged.
func (d Deps) router(w http.ResponseWriter, r *http.Request) {
	var call wire.RouterCall
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRouterBytes)).Decode(&call); err != nil {
		write(w, nil, errs.New(errs.Usage, "the request's body isn't a router call: %v", err))
		return
	}
	if !bytes.HasPrefix(bytes.TrimSpace(call.Input), []byte("{")) {
		write(w, nil, errs.New(errs.Usage, "the router call's input isn't a JSON object"))
		return
	}
	ans := wire.RouterAnswer{Repos: []wire.RouterRepo{}}
	if !claude.MayTarget(call.Event, call.Input) || call.Cwd == "" {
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
	write(w, answerFor(t.Name, call.Event, call.Input, repos, permissions.ReadSettings), nil)
}

// answerFor is the router route's answer to a call of event with input
// in task, whose worktrees are repos: for each repo the call is about, its
// matching hooks, its settings' error, and on PreToolUse its rules'
// decision (permissions.Route), reading each repo's settings file with
// settings. The router's recorded answers are checked against it
// (TestTheRoutersRecordedAnswersAreWispds).
func answerFor(task, event string, input json.RawMessage, repos []permissions.RepoDir, settings func(dir string) ([]byte, error)) wire.RouterAnswer {
	ans := wire.RouterAnswer{Task: task, Repos: []wire.RouterRepo{}}
	for _, rp := range permissions.Route(event, input, repos, settings) {
		ans.Repos = append(ans.Repos, wire.NewRouterRepo(rp.Name, rp.Dir, rp.Hooks, rp.Error, rp.Decision, rp.Rule))
	}
	return ans
}
