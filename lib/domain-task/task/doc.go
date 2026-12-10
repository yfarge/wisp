// Package task owns a task's name and folder, and holds its worktrees. It is the model of work in wisp.db. Today's task row also carries the port number (domain-setup/ports), and the old session columns, still written until migration 13 drops them; the task's session lives in domain-session.
//
// A worktree is identified by repo plus name (backend/ENG-3794), with a stable id behind it, and points at the task it belongs to.
// The worktree rows in Worktree move to domain-worktree/worktree with sqlc, and the task link to domain-task/members.
//
// Create, CreateInTask, Delete, Rename and Migrate write only the task's own records, in the caller's transaction. The commands that call them create, delete or rename the task's session (session.Create, Delete, Rename), and move the snapshot's pane folders (snapshot.MoveDirs) and each agent's resume folder (agent.MoveResumeDirs), in that same transaction.
package task
