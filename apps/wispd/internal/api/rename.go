package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/wire"
)

// renameTask is POST /v1/tasks/rename, wisp rename, started as every task
// command is (startTask), with rename.Prepare's checks and plan, and the
// lines it said: a branch --branch keeps, said before a refusal too.
func (d Deps) renameTask(w http.ResponseWriter, r *http.Request) {
	var in wire.RenameTask
	d.startTask(w, r, "rename", &in, &in.RunCommand, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		p, err := rename.Prepare(ctx, d.Store, compose.RenameConfig(cfg), rename.Request{Ref: in.Ref, To: in.To, Branch: in.Branch}, cwd)
		return plan{Begin: p.Begin, Lines: linesOf(p.Lines)}, err
	})
}
