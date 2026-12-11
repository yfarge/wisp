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
	Args json.RawMessage
	// Outputs are done activities' outputs, by name. An activity a probe
	// found had happened is done with no output: its entry is nil, so an
	// activity that reads it must not rely on it.
	Outputs map[string]json.RawMessage
	Tx      sqlite.Tx // Local only: the transaction its checkpoint commits in
	Out     io.Writer // what the CLI shows
}

// Def is a registered activity: how the engine runs it, finds out whether
// it happened, and undoes it. Do's output is stored as JSON; nil is none.
type Def struct {
	Kind Kind
	Do   func(ctx context.Context, c Call) (output any, err error)
	// Probe is required for Checked. When it answers Happened, the
	// activity is marked done without its output (Call.Outputs).
	Probe func(ctx context.Context, c Call) (probe.Outcome, error)
	// Undo reverses a done activity before the pivot; nil is nothing to
	// undo. A Local one gets c.Tx. It checks before it destroys anything,
	// and returns a conflict when it finds changed or unexpected state:
	// the run then parks rather than lose your work.
	Undo       func(ctx context.Context, c Call) error
	BestEffort bool          // a failure is a warning, and the activity counts as done
	Limit      time.Duration // its deadline after the pivot; 0: the engine's
}
