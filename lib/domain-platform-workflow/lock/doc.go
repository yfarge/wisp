// Package lock owns the lock that keeps one run per task: the
// workflow_lock table. A run takes its task's key when it starts and
// releases it when it ends; a run holds one key at most, and deleting the
// run deletes its lock.
package lock
