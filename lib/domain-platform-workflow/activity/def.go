package activity

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"wisp/lib/common/probe"
	"wisp/lib/gateway/sqlite"
)

// Call is what an activity gets.
type Call struct {
	Args    json.RawMessage
	Outputs map[string]json.RawMessage // done activities' outputs, by name
	Tx      sqlite.Tx                  // Local only: the transaction its checkpoint commits in
	Out     io.Writer                  // what the CLI shows
}

// Def is a registered activity: how the engine runs it, finds out whether
// it happened, and undoes it. Do's output is stored as JSON; nil is none.
type Def struct {
	Kind       Kind
	Do         func(ctx context.Context, c Call) (output any, err error)
	Probe      func(ctx context.Context, c Call) (probe.Outcome, error) // required for Checked
	Undo       func(ctx context.Context, c Call) error                  // nil: nothing to undo; Local gets c.Tx
	BestEffort bool                                                     // a failure is a warning, and the activity counts as done
	Limit      time.Duration                                            // after the pivot; 0: the engine's
}
