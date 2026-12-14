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
	// Input is the run's input, as Start saved it: a workflow whose plan
	// is the same for every run (migrate's) reads what it is for here,
	// not from its steps' Args.
	Input json.RawMessage
	// Outputs are done activities' outputs, by name. An activity a probe
	// found had happened is done with no output: its entry is nil, so an
	// activity that reads it must not rely on it.
	Outputs map[string]json.RawMessage
	// Tx is, for a Local activity only, the transaction its checkpoint
	// commits in. Its Do and Undo write only through Tx: Tx holds the
	// database's write lock, so another transaction opened inside them
	// waits on it, gets SQLITE_BUSY after 5s, and the activity is retried.
	Tx sqlite.Tx
	// Out is where the activity's lines go: the command's stderr, which
	// wispd sends to the run's watchers. Stdout is where what the command
	// prints as its result goes ("wisp: removed …"): its stdout. A
	// gateway's output goes to the same two (package stdio).
	Out    io.Writer
	Stdout io.Writer
}

// Def is a registered activity: how the engine runs it, finds out whether
// it happened, and undoes it. Do's output is stored as JSON; nil is none.
type Def struct {
	Kind Kind
	Do   func(ctx context.Context, c Call) (output any, err error)
	// Probe is required for Checked. When it answers Happened, the
	// activity is marked done without its output (Call.Outputs). When it
	// answers Unknown it returns an error too, saying what it found (the
	// path, file or session it couldn't judge): a run that parks on it
	// gives that as its reason.
	Probe func(ctx context.Context, c Call) (probe.Outcome, error)
	// Undo reverses a done activity before the pivot; nil is nothing to
	// undo. A Local one gets c.Tx. It checks before it destroys anything,
	// and returns a conflict when it finds changed or unexpected state:
	// the run then parks rather than lose your work.
	//
	// It may run more than once: a process cut short after an Undo but
	// before its checkpoint leaves the activity to be undone again, so an
	// Undo treats already undone as done. An Unchecked activity cut short
	// is undone without a probe, so its Undo may run when its Do never
	// did, or stopped part way. A Checked activity that failed is probed:
	// its Do may have done its work before it failed. It is undone when its
	// Probe says it happened, stays failed when it didn't, and parks the
	// run when the Probe can't tell or fails. Its Call.Outputs entry is then what its Do gave
	// before a test's failpoint failed it, and nil after its own error, so
	// an Undo that needs it checks for nil. A BestEffort activity whose Do
	// failed counts as done, but its Undo is skipped: it did nothing to
	// undo.
	Undo func(ctx context.Context, c Call) error
	// UndoFirst, when set, runs before Undo, outside any transaction (its
	// Call has no Tx): work that takes its time, such as a script, which
	// a Local activity's Undo can't do while it holds the store's write
	// lock. It may run more than once, as Undo may. When it fails the run
	// parks there, as when Undo fails, and Undo doesn't run.
	UndoFirst  func(ctx context.Context, c Call) error
	BestEffort bool          // a failure is a warning, and the activity counts as done
	Limit      time.Duration // its deadline after the pivot; 0: the engine's
}
