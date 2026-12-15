package command

import (
	"context"
	"net/http"
	"time"

	"wisp/lib/client"
	"wisp/lib/wire"
)

// askWispd posts in to path, a command that runs no workflow (wisp about,
// done and title) and answers wire.Said, and says the lines wispd
// answered, each on its stream; a refusal says the lines its error
// carries first (the config's warnings), then fails as wispd's error. It
// waits client.ReadBudget for the answer.
func askWispd(path string, in any) error {
	return askWispdWithin(client.ReadBudget, path, in)
}

// askWispdWithin is askWispd, waiting budget for the answer: wisp import's
// work grows with the old records and the folders under worktree_dir.
func askWispdWithin(budget time.Duration, path string, in any) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	var said wire.Said
	err = c.Do(ctx, budget, http.MethodPost, path, in, &said)
	sayLines(err, said.Lines)
	return client.FromWire(err)
}
