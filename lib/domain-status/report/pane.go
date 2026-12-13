package report

import (
	"database/sql"
	"path/filepath"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/tmux"
)

// The wisp pane commands ApplyPane applies.
const (
	PaneRegister  = "register"
	PaneSeen      = "seen"
	PaneStatus    = "status"
	PaneSetResume = "set-resume"
)

// PaneHook is one wisp pane command to apply to a pane: wisp pane
// register, seen, status or set-resume, which tmux and agents run.
type PaneHook struct {
	Command string // PaneRegister, PaneSeen, PaneStatus or PaneSetResume
	// At is when the command ran. Every change it makes is as of At, as a
	// hook's are. Zero is now.
	At time.Time
	// PaneStatus: the status, why, and the harness reporting it.
	Status status.Status
	Reason string
	Agent  string
	// PaneSetResume: the agent's resume command, the folder it resumes
	// in, and its process; or Clear, when the agent asks not to be
	// resumed.
	Resume []string
	Cwd    string
	Owner  *Owner
	Clear  bool
}

// ApplyPane applies a wisp pane command to tmux pane p, whose tags are as
// tmux holds them, in the caller's transaction. It reads neither tmux nor
// ps: what only the command could read comes in h, and p is read by the
// caller. It does what the CLI's own pane commands do:
//   - PaneRegister records the pane and where it is.
//   - PaneSeen, while you are looking at the pane (p.Looking), touches the
//     task, drops the pane's pending note and marks a done pane idle.
//   - PaneStatus changes the pane's status, as a hook's status event does:
//     a pane with no agent gets one of the harness h names.
//   - PaneSetResume records the agent's resume command, the pane's agent
//     being the harness the command runs, or declines one (Clear).
//
// An argument it can't take is a usage error. A pane outside a wisp
// task's session is left alone.
func ApplyPane(tx *sql.Tx, p tmux.Pane, h PaneHook, logf Logf) (Result, error) {
	paneID, taskID, _, err := PaneOf(tx, p.WsPane, p.WsSession)
	if err != nil {
		return Result{}, err
	}
	if paneID == "" || taskID == "" {
		return Result{}, nil
	}
	p.WsPane, p.WsSession = paneID, taskID
	res := Result{Pane: p}
	id := pane.ID(paneID)
	row := pane.Pane{ID: id, SessionID: qid.Qid(taskID), TmuxPane: p.ID, Window: p.Window}
	switch h.Command {
	case PaneRegister:
		return res, pane.RegisterIn(tx, row)
	case PaneSeen:
		if !p.Looking {
			return res, nil // the picker passed through on its way elsewhere
		}
		when := h.At
		if when.IsZero() {
			when = time.Now()
		}
		logf.err("touching task "+taskID, TouchTask(tx, task.ID(taskID), when)) // a focus is activity
		logf.err("dropping the notification for "+paneID, notify.DropIn(tx, id))
		changed, err := status.SeenIn(tx, id, h.At)
		if err != nil {
			return Result{}, err
		}
		res.Changed = Changed{Changed: changed, Window: p.Window}
		return res, nil
	case PaneStatus:
		switch h.Status {
		case status.None, status.Working, status.NeedsYou, status.Done, status.Idle:
		default:
			return Result{}, errs.New(errs.Usage, "%q isn't a pane status", h.Status)
		}
		c := status.Change{Status: h.Status, Reason: h.Reason, Agent: h.Agent, Source: status.SourceHook, Notify: true, At: h.At}
		res.Changed, err = change(tx, p, c, agent.SourceHook, "", logf)
		return res, err
	case PaneSetResume:
		if err := pane.RegisterIn(tx, row); err != nil {
			return Result{}, err
		}
		if h.Clear {
			return res, agent.DeclineResumeIn(tx, id)
		}
		if len(h.Resume) == 0 {
			return Result{}, errs.New(errs.Usage, "set-resume names no command")
		}
		// A harness recording its own resume command is the pane's agent.
		_, applies, err := agent.StartIn(tx, id, qid.Qid(taskID), filepath.Base(h.Resume[0]), agent.SourceHook, "", h.At)
		if err != nil || !applies {
			return Result{}, err // a late command: the pane's agent is another's now
		}
		r := agent.Resume{Command: h.Resume, Cwd: h.Cwd}
		if h.Owner != nil {
			r.OwnerPID, r.OwnerStarted = h.Owner.PID, h.Owner.Started
		}
		return res, agent.SetResumeIn(tx, id, r)
	}
	return Result{}, errs.New(errs.Usage, "wisp pane has no command %q", h.Command)
}
