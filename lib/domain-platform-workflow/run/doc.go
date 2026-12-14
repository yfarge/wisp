// Package run owns workflow runs and the engine that executes them.
//
// The workflow_run table holds one row per run of a workflow on a task,
// with its caller, its environment, its state and its owner. A run's
// activities are activity's rows and its lock is lock's; deleting a run
// deletes both. A run outlives its task: task_id has no foreign key.
// Held meets the unfinished run that holds a task before a command plans,
// as Start would: parked is the parked error (ParkedError), else busy
// (BusyError).
//
// The engine (Engine) starts a run with its whole plan, its caller and
// its environment, less secret-named variables (Storable), owned by the
// process that starts it (Start). It then executes it: it claims the run
// by compare-and-set on its epoch, runs each activity in order as the
// run's caller, and checkpoints each one. Every write after the claim
// carries the epoch; a write that changes no row means another process
// took the run, and the engine stops (ErrLostClaim). A local activity
// commits with its checkpoint. A checked or unchecked one is marked
// started first; on resume a checked one is probed and an unchecked one
// runs again. A probe that can't tell parks the run, naming its ways
// out: wisp workflow resume, and before the pivot wisp workflow cancel,
// at it or past it wisp workflow cancel --abandon. Failures with no code
// are tried again after the backoff.
//
// Before the pivot, or at it, a failure or a cancel undoes the done
// activities in reverse (undo.go). A failed checked activity is probed
// first, and undone only when its probe says it happened. Each undo
// checks first, and a conflict, or a probe that can't tell, parks the
// run rather than lose work, naming its ways out: clear what it found and
// cancel again, or abandon. After the pivot a failure, or an activity
// past its time limit, parks the run. The process's signals (Signal)
// cancel, park or release the run after the current activity
// (control.go); an activity before the pivot that fails while a cancel
// is pending is undone as a cancel.
//
// A run parks, keeping its lock, when it can't go on by itself, and
// stores the activity it parked at (Run.At); a run parked while undoing
// finishes its undo when resumed (Run.Undo). A process that executes a
// stored run starts with its environment and the resuming process's
// secret-named variables (ResumeEnv). Another process may ask a running
// run to cancel (RequestCancel), undo a parked or interrupted one before
// its pivot (CancelParked), or, as the user, abandon one past its pivot
// or parked in its undo (Abandon). At an end state the engine clears its
// environment, releases its lock and sweeps runs that ended more than 30
// days ago.
package run
