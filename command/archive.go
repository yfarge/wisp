package command

import (
	"fmt"
	"os"

	"ws/tmux"
	"ws/workspace"
)

// RunArchive is `ws archive <name>`: it saves the session's snapshot and
// stops it, keeping the worktree, the record, the database and the number.
// The workspace is hidden from the default list; ws resume brings it back,
// agents and all.
func RunArchive(args []string) {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: ws archive <name>")
		os.Exit(1)
	}
	st := openStore()
	defer st.Close()
	members, err := workspace.ResolveSession(st, args[0], currentRepoName())
	if err != nil {
		fatal("%v", err)
	}
	w := members[0] // a task is archived whole: it has one session
	session := w.SessionName()

	if err := workspace.SetArchived(st, w.SessionID, true); err != nil {
		fatal("%v", err)
	}
	if tmux.SessionExists(session) {
		captureSnapshots(st, processes())
		if tmux.CurrentSession() == session {
			if err := tmux.SwitchToLast(); err != nil {
				fatal("archived, but couldn't switch away to stop the session: %v", err)
			}
		}
		fmt.Printf("ws: archived %s; ws resume %s brings it back\n", session, session)
		// Last: from inside the session, this process stops with it.
		if err := tmux.KillSession(session); err != nil {
			fatal("%v", err)
		}
		return
	}
	fmt.Printf("ws: archived %s; ws resume %s brings it back\n", session, session)
}
