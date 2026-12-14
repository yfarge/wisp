package command

import (
	"context"
	"net/http"

	"wisp/lib/wire"
)

// askWispd posts in to path, a command that runs no workflow (wisp about,
// done, title and import) and answers wire.Said, and says the lines wispd
// answered, each on its stream; a refusal says the lines its error
// carries first (the config's warnings), then fails as wispd's error.
func askWispd(path string, in any) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	var said wire.Said
	err = c.Do(ctx, readBudget, http.MethodPost, path, in, &said)
	sayLines(err, said.Lines)
	return fromWire(err)
}
