package command

import (
	"context"
	"time"

	"wisp/lib/client"
	"wisp/lib/domain-orchestration/view"
)

// readBudget is how long list, info and workflow wait for wispd to answer
// a read: its Gather may run cold, its caches empty.
const readBudget = 5 * time.Second

// items is every task's Item, read through c within budget (0: no cap).
func items(ctx context.Context, c *client.Client, budget time.Duration) ([]view.Item, error) {
	got, err := c.Tasks(ctx, budget)
	if err != nil {
		return nil, fromWire(err)
	}
	out := make([]view.Item, len(got.Tasks))
	for i, t := range got.Tasks {
		out[i] = itemOf(t)
	}
	return out, nil
}
