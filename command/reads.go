package command

import (
	"context"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/wire"
)

// daemon returns a client of a wispd running this build: client.Reach's
// Daemon, with launchd.Kickstart and 2 s; on failure, the error of
// Decision 1.
func daemon(ctx context.Context) (*client.Client, error) {
	r, err := client.DefaultReach()
	if err != nil {
		return nil, errs.New(errs.Internal, "%w", err)
	}
	return r.Daemon(ctx)
}

// items is every task's Item, read through c within budget (0: no cap).
func items(ctx context.Context, c *client.Client, budget time.Duration) ([]view.Item, error) {
	got, err := c.Tasks(ctx, budget)
	if err != nil {
		return nil, client.FromWire(err)
	}
	return itemsOf(got), nil
}

// itemsOf is the Items of GET /v1/tasks's reply.
func itemsOf(got wire.Tasks) []view.Item {
	out := make([]view.Item, len(got.Tasks))
	for i, t := range got.Tasks {
		out[i] = itemOf(t)
	}
	return out
}
