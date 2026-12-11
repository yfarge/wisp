// Package run owns workflow runs: the workflow_run table, one row per run
// of a workflow on a task, with its caller, its environment, its state and
// its owner. A run's activities are activity's rows and its lock is lock's;
// deleting a run deletes both. A run outlives its task: task_id has no
// foreign key. The engine that executes runs comes in stage 6's next task.
package run
