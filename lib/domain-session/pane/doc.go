// Package pane owns wisp's pane id, the session the pane belongs to, when it was created, the tmux pane id while live and the window.
//
// Register records a pane in its session or updates where it is; a pane registered again keeps its session and creation time. Get reads one pane, or the zero Pane when there is none. Insert and Place do the same inside a caller's transaction, which status.Set uses to register a pane it hasn't seen. Forget drops the tmux pane id when the pane is gone. Of finds the tmux pane a process runs in. ResolveTag reads a pane's @ws_pane tag as its id without changing tmux: a qid is itself, a display id (a tag set before migration 16) is looked up, and one no row has is none.
//
// The pane table holds only these columns; deleting a session deletes its panes. status keeps its readers (Get, ByTmuxPane, Live, Placed, SessionPanes, Reporting), which read a pane's session from session_id and join pane to the status its agent or setup run holds, until stage 7: hooks read one pane at a time, and the status line isn't an Item. The composer reads panes through status.Reporting.
package pane
