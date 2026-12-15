package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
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

// items is every task, read through c within budget (0: no cap).
func items(ctx context.Context, c *client.Client, budget time.Duration) ([]wire.Task, error) {
	got, err := c.Tasks(ctx, budget)
	if err != nil {
		return nil, client.FromWire(err)
	}
	return got.Tasks, nil
}

// sayConfig asks c's wispd for config.toml as it reads now (GET
// /v1/config) and says its warnings on stderr, a line each, as list and
// info always have. A file that doesn't decode is the error "failed to
// load config: " and the decoder's own.
func sayConfig(ctx context.Context, c *client.Client) error {
	rep, err := c.Config(ctx, client.ReadBudget)
	if err != nil {
		return client.FromWire(err)
	}
	for _, line := range rep.Warnings {
		fmt.Fprintln(os.Stderr, line)
	}
	if rep.Error != "" {
		return errs.New(errs.Internal, "failed to load config: %w", errors.New(rep.Error))
	}
	return nil
}
