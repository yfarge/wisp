// Package activity owns the activities a workflow run executes: the
// workflow_activity table, one row per step of a run's plan, by seq. A
// run's plan is saved whole when it starts; each row then records how far
// its activity got. Its queries touch only workflow_activity: whether a
// write may happen (the run's epoch) is run's to check, in the same
// transaction (run.Checkpoint). Def is what a workflow registers for each
// activity: its kind, Do, Probe, Undo and UndoFirst; Call is what each of them gets,
// the run's input among it.
package activity
