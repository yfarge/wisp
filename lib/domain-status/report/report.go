package report

import (
	"database/sql"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/status"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Changed is what a status change did, for the work after its commit: the
// window whose icon to redraw, and whether a note is owed (start the
// waker).
type Changed struct {
	Changed bool
	Window  string
	Owed    bool
	// Agent is the pane's agent the change went to; "" when it went to a
	// setup run, or to none.
	Agent agent.ID
}

// Report applies a status change to pane p, whose tags are qids, in one
// transaction: the CLI's report, for `wisp pane status` and setup's
// window. It doesn't tag p (Tag). Redraw the icon and start the waker
// after it (After).
func Report(st *sqlite.Store, p tmux.Pane, c status.Change, source, conversationID string, logf Logf) (Changed, error) {
	if p.WsPane == "" || p.WsSession == "" {
		return Changed{}, nil
	}
	tx, err := st.DB.Begin()
	if err != nil {
		return Changed{}, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ch, err := change(tx, p, c, source, conversationID, logf)
	if err != nil {
		return Changed{}, err
	}
	return ch, tx.Commit()
}

// change applies a status change to the pane p, in the caller's
// transaction, and registers p. A status is held by the pane's agent, so a
// change in a pane with no open agent starts one, named by the harness the
// change names: wisp missed its SessionStart, or the harness reports by
// hand. A change older than the pane's agent, or than the end of its last
// one, or than the pane's last status change when it has no agent
// (lateForPane), applies nothing (agent.StartIn). A setup window's status
// is its setup run's. A done you watched happen is idle. When it changes
// the status, it touches the task's worktrees and, when the change asks,
// schedules the note it owes.
func change(tx *sql.Tx, p tmux.Pane, c status.Change, source, conversationID string, logf Logf) (Changed, error) {
	paneID, taskID := pane.ID(p.WsPane), qid.Qid(p.WsSession)
	if err := pane.RegisterIn(tx, pane.Pane{ID: paneID, SessionID: taskID, TmuxPane: p.ID, Window: p.Window}); err != nil {
		return Changed{}, err
	}
	var out Changed
	if c.SetupRunID == 0 {
		if c.Status != status.None {
			if late, err := lateForPane(tx, paneID, c.At); err != nil || late {
				return Changed{}, err
			}
			id, applies, err := agent.StartIn(tx, paneID, taskID, c.Agent, source, conversationID, c.At)
			if err != nil || !applies {
				return Changed{}, err // a late change: the pane's agent is another's now
			}
			out.Agent = id
		} else {
			id, open, err := agent.CurrentIn(tx, paneID)
			if err != nil || !open {
				return Changed{}, err // a pane with no agent has no status to clear
			}
			out.Agent = id
		}
	}
	c.PaneID, c.SessionID, c.TmuxPane, c.Window = paneID, taskID, p.ID, p.Window
	if c.Status == status.Done && p.Looking {
		c.Status = status.Idle // you watched it finish
	}
	changed, err := status.SetIn(tx, c)
	if err != nil || !changed {
		return out, err
	}
	out.Changed, out.Window = true, p.Window
	at := c.At
	if at.IsZero() {
		at = time.Now()
	}
	logf.err("touching task "+p.WsSession, TouchTask(tx, task.ID(p.WsSession), at))
	if c.Notify && notify.Owed(c.Status) {
		err := notify.ScheduleIn(tx, paneID)
		logf.err("scheduling a notification for "+p.WsPane, err)
		out.Owed = err == nil
	}
	return out, nil
}

// lateForPane reports whether a hook at at is late for a pane with no
// open agent: a status in the pane changed after it. The end of the
// pane's last agent can't tell, as a resume in another pane moves that
// agent, and its end, away: a late hook would start an agent here that
// nothing ends. A zero at is now, and never late.
func lateForPane(tx *sql.Tx, paneID pane.ID, at time.Time) (bool, error) {
	if at.IsZero() {
		return false, nil
	}
	if _, open, err := agent.CurrentIn(tx, paneID); err != nil || open {
		return false, err
	}
	return status.PaneChangedAfter(tx, paneID, at)
}

// TouchTask records activity in a task's worktrees, in the caller's
// transaction; an older time than the one recorded changes nothing. A
// session id that names no task touches nothing.
func TouchTask(tx sqlite.Tx, taskID task.ID, at time.Time) error {
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	return worktree.Touch(tx, ids, at)
}

// SetIcon sets a tmux window's @ws_icon.
type SetIcon func(window, icon string) error

// RefreshIcon redraws a window's icon from its panes' statuses. It is
// cosmetic: the next check redraws it, so a failure is dropped.
func RefreshIcon(st *sqlite.Store, window string, set SetIcon) {
	if window == "" || set == nil {
		return
	}
	if icon, err := status.WindowIcon(st, window); err == nil {
		_ = set(window, icon)
	}
}
