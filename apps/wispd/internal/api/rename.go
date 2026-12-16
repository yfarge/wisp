package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/wire"
)

// renameTask is POST /v1/tasks/rename, wisp rename, started as every task
// command is (startTask), with rename.Check before the config is read,
// then rename.Prepare's checks and plan, and the lines it said: a branch
// --branch keeps, said before a refusal too.
func (d Deps) renameTask(w http.ResponseWriter, r *http.Request) {
	var in wire.RenameTask
	req := func() rename.Request { return rename.Request{Ref: in.Ref, To: in.To, Branch: in.Branch} }
	check := func(context.Context, string) error { return rename.Check(req()) }
	d.startTask(w, r, "rename", &in, &in.RunCommand, check, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		p, err := rename.Prepare(ctx, d.Store, compose.RenameConfig(cfg), req(), cwd)
		return plan{Begin: p.Begin, Lines: linesOf(p.Lines)}, err
	})
}
