// Package pane owns wisp's pane id, the session the pane belongs to, when it was created, the tmux pane id while live and the window.
//
// Register records a pane in its session or updates where it is; a pane registered again keeps its session and creation time. Get reads one pane, or the zero Pane when there is none. Insert and Place do the same inside a caller's transaction, which status.Set uses to register a pane it hasn't seen. Forget drops the tmux pane id when the pane is gone. SessionName gives the tmux name of a pane's session. Of finds the tmux pane a process runs in.
//
// The pane table holds only these columns; deleting a session deletes its panes. status keeps its readers (Get, ByTmuxPane, Live, Placed, SessionPanes), which read a pane's session from session_id and join pane to the status its agent or setup run holds, until the composer reads across owners in stage 5.
package pane
