// Package session owns wisp's record of each tmux session: its id (the @ws_session tag), the key its owner gave it, its tmux name, and whether it was stopped on purpose.
//
// The key is a task's id, which session stores without interpreting it. A session's id is its key, its task's qid: sessions get no qid of their own. Writes take the caller's transaction, so a command can create, rename or delete a session with its task. Deleting a session deletes its snapshot.
package session
