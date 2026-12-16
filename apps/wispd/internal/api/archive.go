package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/wire"
)

// archiveTask is POST /v1/tasks/archive, wisp archive, started as every
// task command is (startTask), with archive.Prepare's checks and plan. An
// archive from inside the session it stops is InOwnSession: the caller
// leaves it to wispd rather than watch the run, whose stop switches its
// terminal away.
func (d Deps) archiveTask(w http.ResponseWriter, r *http.Request) {
	var in wire.ArchiveTask
	d.startTask(w, r, "archive", &in, &in.RunCommand, nil, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		p, err := archive.Prepare(ctx, d.Store, compose.ArchiveConfig(cfg), archive.Request{Ref: in.Ref}, cwd)
		return plan{Begin: p.Begin, InOwnSession: p.InOwnSession}, err
	})
}
