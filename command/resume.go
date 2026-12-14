// command/resume.go
package command

import (
	"os"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/resume"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/log"
)

const resumeUsage = "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]"

func RunResume(args []string) error {
	args, noAttach := takeFlag(args, "--no-attach")
	args, all := takeFlag(args, "--all")
	if caller().Kind == actor.Agent {
		noAttach = true // an agent's resume never takes over your screen
	}
	if all && len(args) == 0 {
		// It resumes every task, not only an agent's sub tasks.
		if err := refuseAgent(caller(), "task", "resume", policycheck.Facts{}); err != nil {
			return err
		}
		return resumeAll(noAttach)
	}
	if len(args) != 1 || all {
		return errs.UsageText(resumeUsage)
	}

	name := args[0]

	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, err := lookupChange(st, cfg.Task, name)
	if err != nil {
		return err
	}
	by := currentActor(st)
	if err := refuseAgent(by, "task", "resume", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	// Decision 29: a run on the task is met first. One cut short is
	// finished, and a parked or busy one is the error: an archive going on
	// would stop the session this brings back. The finished run may have
	// archived the task, or removed it, so it is read again.
	if h, err := meetTaskHolder(st, t.Task.ID); err != nil {
		return err
	} else if h != nil {
		if t, err = lookupChange(st, cfg.Task, name); err != nil {
			return err
		}
	}
	members := t.Members
	ws := members[0]
	if gone := goneWorktrees(members); gone != "" {
		return errs.New(errs.NotFound, "the worktree of %s no longer exists", gone)
	}
	// Written again on every resume, so a change to [task] settings (or
	// to wisp's path), or a skill a repo gained, reaches the task before
	// its agent starts.
	if ws.Folder != "" {
		writeTaskSettings(cfg.Task, ws.Folder, os.Stderr)
		resume.LinkSkills(os.Stderr, ws.Folder, members, false)
	}
	sessionName := ws.SessionName()
	if renamed := tmux.SessionWithID(string(ws.TaskID)); renamed != "" {
		sessionName = renamed // you renamed it in tmux: it's still this one
	}
	wasArchived := ws.Archived
	if ws.Archived {
		if err := setTaskArchived(st, ws.TaskID, false); err != nil {
			return err
		}
	}
	log.Debug("resuming", "name", name, "session", sessionName)

	// A session that isn't running is rebuilt from its snapshot, or from
	// [[windows]] when it has none.
	built := false
	if !tmux.SessionExists(sessionName) {
		snap, _ := snapshot.Get(st, ws.TaskID.Qid())
		recs := loadRecords(st, []string{string(ws.TaskID)})
		starts, err := buildSession(st, resume.Config{Repo: cfg.Repo, Session: cfg.Session, Agent: cfg.Agent}, members, snap, recs)
		// Started even when building failed partway: their records are
		// marked tried, so the next resume would start them fresh.
		var sum summary
		startAgents(starts, &sum, runIn)
		if err != nil {
			return err
		}
		built = true
	}
	// Resumed when it was archived or stopped; attaching to a running,
	// unarchived task changes nothing.
	if wasArchived || built {
		recordEvent(st, by, eventlog.Event{Kind: eventlog.TaskResumed, Task: ws.TaskName, TaskID: ws.TaskID.Qid()})
	}

	// Tag sessions made before wisp.db, so they carry their id too.
	// A tag set before migration 16 holds the task's display id: it's left
	// as it is.
	if !tagNames(sessionTagOf(sessionName), ws.TaskID) {
		if err := setSessionTag(sessionName, ws.TaskID); err != nil {
			return err
		}
	}
	resumeDeps(st, resume.Config{}).TagPanes(sessionName)

	// A running session whose last setup failed gets a fresh setup window,
	// unless the failed one is still open with its retry key.
	for _, m := range members {
		if !built && setupruns.NeedsRerun(st, m.ID) && !tmux.WindowExists(sessionName, setupWindowName(m)) {
			id, err := beginSetup(st, cfg.Repo, m)
			if err != nil {
				return err
			}
			if id != "" {
				if err := openSetupWindow(m, id); err != nil {
					return err
				}
			}
		}
	}

	if noAttach {
		return nil
	}
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// setTaskArchived archives or brings back every worktree of a task, in one
// transaction.
func setTaskArchived(st *sqlite.Store, taskID task.ID, archived bool) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.SetArchived(tx, ids, archived); err != nil {
		return err
	}
	return tx.Commit()
}
