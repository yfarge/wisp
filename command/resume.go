// command/resume.go
package command

import (
	"fmt"
	"os"

	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/gateway/tmux"
	"wisp/log"
)

func RunResume(args []string) {
	args, noAttach := takeFlag(args, "--no-attach")
	args, all := takeFlag(args, "--all")
	if isAgent() {
		noAttach = true // an agent's resume never takes over your screen
	}
	if all && len(args) == 0 {
		// It resumes every task, not only an agent's sub tasks.
		exitOn(refuseAgent(caller(), "task", "resume", policycheck.Facts{}))
		resumeAll(noAttach)
		return
	}
	if len(args) != 1 || all {
		fmt.Fprintln(os.Stderr, "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]")
		os.Exit(1)
	}

	name := args[0]

	st := orExit(openStore())
	defer st.Close()
	cfg := orExit(loadConfig())
	t := orExit(lookupChange(st, cfg, name))
	actor := currentActor(st)
	exitOn(refuseAgent(actor, "task", "resume", policycheck.Facts{Task: string(t.Task.ID)}))
	members := t.Members
	ws := members[0]
	if gone := goneWorktrees(members); gone != "" {
		fatal("the worktree of %s no longer exists", gone)
	}
	// Written again on every resume, so a change to [task] settings (or
	// to wisp's path) reaches the task before its agent starts.
	if ws.Folder != "" {
		writeTaskSettings(cfg, ws.Folder)
	}
	sessionName := ws.SessionName()
	if renamed := tmux.SessionWithID(string(ws.TaskID)); renamed != "" {
		sessionName = renamed // you renamed it in tmux: it's still this one
	}
	wasArchived := ws.Archived
	if ws.Archived {
		if err := setTaskArchived(st, ws.TaskID, false); err != nil {
			fatal("%v", err)
		}
	}
	log.Debug("resuming", "name", name, "session", sessionName)

	// A session that isn't running is rebuilt from its snapshot, or from
	// [[windows]] when it has none.
	built := false
	if !tmux.SessionExists(sessionName) {
		snap, _ := snapshot.Get(st, ws.TaskID.Qid())
		recs := loadRecords(st, []string{string(ws.TaskID)})
		starts, err := buildSession(st, cfg, members, snap, recs)
		// Started even when building failed partway: their records are
		// marked tried, so the next resume would start them fresh.
		var sum summary
		startAgents(st, starts, &sum)
		if err != nil {
			fatal("%v", err)
		}
		built = true
	}
	// Resumed when it was archived or stopped; attaching to a running,
	// unarchived task changes nothing.
	if wasArchived || built {
		recordEvent(st, actor, eventlog.Event{Kind: eventlog.TaskResumed, Task: ws.TaskName, TaskID: ws.TaskID.Qid()})
	}

	// Tag sessions made before wisp.db, so they carry their id too.
	// A tag set before migration 16 holds the task's display id: it's left
	// as it is.
	if !tagNames(sessionTagOf(sessionName), ws.TaskID) {
		if err := setSessionTag(sessionName, ws.TaskID); err != nil {
			fatal("%v", err)
		}
	}
	tagPanes(st, sessionName)

	// A running session whose last setup failed gets a fresh setup window,
	// unless the failed one is still open with its retry key.
	for _, m := range members {
		if !built && setupruns.NeedsRerun(st, m.ID) && !tmux.WindowExists(sessionName, setupWindowName(m)) {
			if id := orExit(beginSetup(st, cfg, m)); id != 0 {
				if err := openSetupWindow(m, id); err != nil {
					fatal("%v", err)
				}
			}
		}
	}

	if noAttach {
		return
	}
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
