package api

import (
	"net/http"
	"strconv"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/prune"
	"wisp/lib/wire"
)

// prunePlan is GET /v1/prune?older-than=<days>: wisp prune's candidates
// (prune.Plan), at wispd's clock. It reads git for each worktree, so the
// client waits as long as for a start (client.StartBudget). It reads no
// config, as the command didn't, and checks no caller: agents may run
// wisp prune, and each answer's archive or remove is checked as the
// caller. wispd never prunes on its own.
func (d Deps) prunePlan(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("older-than")
	days, err := strconv.Atoi(q)
	if err != nil || days <= 0 {
		d.reply(w, nil, errs.New(errs.Usage, "older-than takes a number of days, not %q", q))
		return
	}
	cands, err := prune.Plan(r.Context(), d.Store, d.now(), time.Duration(days)*24*time.Hour)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	out := wire.PrunePlan{Candidates: []wire.PruneCandidate{}}
	for _, c := range cands {
		out.Candidates = append(out.Candidates, wire.PruneCandidate{Worktree: c.Worktree.Address(), Task: c.Worktree.SessionName(),
			Path: c.Worktree.Path, State: c.State, Archived: c.Worktree.Archived, Idle: c.Idle})
	}
	d.reply(w, out, nil)
}
