// Package task owns a task's name and folder: the task table, and only this package writes it. It is the model of work in wisp.db. The task's session lives in domain-session, named after the task.
//
// A worktree's own record is domain-worktree's (worktree.Worktree), and which task it is in is domain-task/members'. Worktree here is the two together, with its task's name and folder and who added the worktree: Join makes it from a worktree's record and its task's, and List, Members and ResolveWorktree read it from both, and leave out a worktree in no task.
//
// A worktree is in a task when its task's folder isn't its path.
//
// Archived reports whether a task is archived: it has worktrees and every one is. InOldLayout reports whether a worktree's path is in the old layout: outside the tasks folder, both judged by paths.Real, and a worktree with no path is.
//
// The package reads only the task table. A task's number is domain-setup/ports' (ports.Number), so neither Task nor Worktree carries it.
//
// A task has a parent (parent_id), the task an agent started it from: CreateRecords records it when it makes the task, and removing the parent sets it to NULL. Parents maps each task that has one to it, and All reads every task with its parent and done mark; subtasks walks those links (Children, Descendants) and computes an agent's Scope. Exists reports whether an id names a task.
//
// A task can be marked ready to remove, with why and when (done_reason, done_at). SetDone sets the mark, stamping now when given no time, or clears it with an empty reason; an id that names no task is an error.
//
// The services in service.go are what wisp's add, remove and migrate call. Each checks the policy first, as the caller ctx carries, and refuses with no caller (check.ErrNoCaller). CreateRecords writes an add's task (when new, with its planned id), worktrees and members in the caller's transaction, and refuses, for any caller, a task of that name made or replaced since the add was planned; DeleteRecords undoes it. MakeFolder and RemoveFolderIfEmpty make and remove a task's folder, and RemoveFolder deletes it once its last worktree went, keeping any worktree in it that isn't the task's, and any folder outside the root it is given; SetAboutIn and SetArchivedIn set its outcome line and archive it in the caller's transaction, and RestoreAboutIn sets a line back only while the line is still the one that replaced it; SetAddedArchivedIn archives only the worktrees an add has just added, under the add's own key. MoveFolder and MoveRecords serve migrate and rename, checking task/migrate or task/rename by the why they take (check.Why): MoveFolder renames a task's folder to its new place, never over what is there, and MoveRecords moves its worktrees' paths and its name and folder in the caller's transaction. MembersIn is Members through a transaction the caller has.
//
// CreateRecords writes what wisp add records, in the caller's transaction: the task when it is new, and the worktrees and their member rows; the add writes the new task's session in that same transaction. Create, Delete, Rename and Migrate write only the task row, in the caller's transaction. The commands that call them record or delete the worktree (worktree.Insert, Delete, SetPlace) and its member row (members.Add, Remove), create, delete or rename the task's session (session.Create, Delete, Rename), and move the snapshot's pane folders (snapshot.MoveDirs) and each agent's resume folder (agent.MoveResumeDirs), in that same transaction.
package task
