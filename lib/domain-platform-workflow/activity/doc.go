// Package activity owns the activities a workflow run executes: the
// workflow_activity table, one row per step of a run's plan, by seq. A
// run's plan is saved whole when it starts; each row then records how far
// its activity got. Its queries touch only workflow_activity: whether a
// write may happen (the run's epoch) is run's to check, in the same
// transaction (run.Checkpoint).
package activity
