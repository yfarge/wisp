// Package pane owns wisp's pane id, the tmux pane id while live and the window.
//
// Register records a pane or updates where it is. Insert and Place do the same inside a caller's transaction, which status.Set uses to register a pane it hasn't seen. Forget drops the tmux pane id when the pane is gone. Of finds the tmux pane a process runs in.
//
// The pane table holds only these columns. status keeps its readers (Get, ByTmuxPane, Live, Placed, SessionPanes), which join pane to the status its agent or setup run holds, until the composer reads across owners in stage 5.
package pane
