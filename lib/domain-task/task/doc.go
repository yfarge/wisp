// Package task owns a task's name and folder: the task table, and only this package writes it. It is the model of work in wisp.db. The task's session lives in domain-session, named after the task.
//
// A worktree's own record is domain-worktree's (worktree.Worktree), and which task it is in is domain-task/members'. Worktree here is the two together, with its task's name and folder and who added the worktree: Join makes it from a worktree's record and its task's, and List, Members and Resolve read it from both, and leave out a worktree in no task.
//
// A worktree is in a task when its task's folder isn't its path.
//
// Archived reports whether a task is archived: it has worktrees and every one is. InOldLayout reports whether a worktree's path is in the old layout: outside the tasks folder, both judged by paths.Real, and a worktree with no path is.
//
// The package reads only the task table. A task's number is domain-setup/ports' (ports.Number), so neither Task nor Worktree carries it.
//
// A task has a parent (parent_id), the task an agent started it from: CreateInTask records it when it makes the task, and removing the parent sets it to NULL. Parents maps each task that has one to it, and All reads every task with its parent and done mark; subtasks walks those links (Children, Descendants) and computes an agent's Scope. Exists reports whether an id names a task.
//
// A task can be marked ready to remove, with why and when (done_reason, done_at). SetDone sets the mark, stamping now when given no time, or clears it with an empty reason; an id that names no task is an error.
//
// Create, CreateInTask, Delete, Rename and Migrate write only the task row, in the caller's transaction. The commands that call them record or delete the worktree (worktree.Insert, Delete, SetPlace) and its member row (members.Add, Remove), create, delete or rename the task's session (session.Create, Delete, Rename), and move the snapshot's pane folders (snapshot.MoveDirs) and each agent's resume folder (agent.MoveResumeDirs), in that same transaction.
package task
