package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/wire"
)

// removeTask is POST /v1/tasks/remove, wisp remove, started as every task
// command is (startTask), with remove.Prepare's checks and plan, and the
// lines it said. A remove that closes the window its caller runs in is
// InOwnSession: the caller says the lines and leaves, rather than watch
// the run and die with its window.
func (d Deps) removeTask(w http.ResponseWriter, r *http.Request) {
	var in wire.RemoveTask
	d.startTask(w, r, "remove", &in, &in.RunCommand, nil, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		p, err := remove.Prepare(ctx, d.Store, compose.RemoveConfig(cfg), remove.Request{Ref: in.Ref, Force: in.Force,
			AllowUnpushed: in.AllowUnpushed, DeleteBranch: in.DeleteBranch}, cwd)
		return plan{Begin: p.Begin, Lines: linesOf(p.Lines), InOwnSession: p.InOwnSession}, err
	})
}
