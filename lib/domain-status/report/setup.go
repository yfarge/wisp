package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// The setup consumers' names are their places in the log: one renamed is
// a new consumer, which starts at the end and misses what came before.
const (
	SetupConsumerName     = "status/setup"
	SetupIconConsumerName = "status/setup-icon"
)

// SetupConsumers read setup.failed (runs.SetupFailed): the failed run's
// setup window needs you, with a note owed, as of the run's end. The
// first sets the status in the event's transaction; the second, which
// runs after it in the same pass, redraws the window's icon with set,
// outside the store. wispd runs both.
func SetupConsumers(st *sqlite.Store, set SetIcon, logf Logf) []consumer.Consumer {
	return []consumer.Consumer{
		{Name: SetupConsumerName, Types: []string{runs.SetupFailed}, Handle: func(ctx context.Context, tx sqlite.Tx, e log.Envelope) error {
			return setupFailed(tx, e, logf)
		}},
		{Name: SetupIconConsumerName, Types: []string{runs.SetupFailed}, Deliver: func(_ context.Context, e log.Envelope) error {
			p, err := failedPayload(e)
			if err != nil || p.PaneID == "" {
				return err
			}
			pn, err := status.Get(st, p.PaneID)
			if err == nil && pn != nil {
				RefreshIcon(st, pn.Window, set)
			}
			return nil // cosmetic: the next change redraws it
		}},
	}
}

func failedPayload(e log.Envelope) (runs.FailedPayload, error) {
	var p runs.FailedPayload
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return p, fmt.Errorf("event %s's setup run: %w", e.ID, err)
	}
	return p, nil
}

// setupFailed sets the failed run's window to needs you, in tx. A run in
// a terminal has no window. A window that shows a newer run now, or is
// gone, is left alone; a change to the run's status after its end (the
// window closed) makes this one late, and it applies nothing.
func setupFailed(tx sqlite.Tx, e log.Envelope, logf Logf) error {
	p, err := failedPayload(e)
	if err != nil || p.PaneID == "" {
		return err
	}
	latest, err := status.LatestRunOfPane(tx, p.PaneID)
	if err != nil || latest != p.SetupRun.Qid() {
		return err
	}
	sqlTx, ok := tx.(*sql.Tx)
	if !ok {
		return fmt.Errorf("setup.failed needs a transaction, got %T", tx)
	}
	_, err = SetRunStatus(sqlTx, p.PaneID, status.Change{Status: status.NeedsYou, Reason: status.ReasonSetupFailed,
		SetupRunID: p.SetupRun.Qid(), Notify: true, At: e.ProducedAt}, logf)
	return err
}

// SetRunStatus applies c, a setup run's status change (c.SetupRunID), to
// its setup window, the registered pane paneID, in tx: setup's own source
// and agent. A pane wisp doesn't know, or of no task, is left alone.
func SetRunStatus(tx *sql.Tx, paneID pane.ID, c status.Change, logf Logf) (Changed, error) {
	pn, err := status.GetIn(tx, paneID)
	if err != nil || pn == nil || pn.SessionID == "" {
		return Changed{}, err
	}
	c.Agent, c.Source = "setup", status.SourceSetup
	tp := tmux.Pane{ID: pn.TmuxPane, WsPane: string(pn.ID), WsSession: string(pn.SessionID), Window: pn.Window}
	return change(tx, tp, c, agent.SourceHook, "", logf)
}

// RunWorktree is setup run id and the worktree it is of, in its task. A
// run that isn't there fails with sql.ErrNoRows; one whose worktree is
// in no task is not_found.
func RunWorktree(q sqlite.Tx, id runs.ID) (*runs.Run, *task.Worktree, error) {
	r, err := runs.GetIn(q, id)
	if err != nil {
		return nil, nil, err // sql.ErrNoRows for a run that isn't there
	}
	taskID, err := taskmembers.TaskOf(q, r.WorktreeID)
	if err != nil {
		return nil, nil, fmt.Errorf("the task of setup run %s: %w", id.DisplayID(), err)
	}
	ws, err := task.MembersIn(q, taskID)
	if err != nil {
		return nil, nil, err
	}
	for _, w := range ws {
		if w.ID == r.WorktreeID {
			return r, w, nil
		}
	}
	return nil, nil, errs.New(errs.NotFound, "setup run %s's worktree isn't in its task", id.DisplayID())
}

// FinishSetup records the end of setup run id, with exit code code at at,
// in tx: runs.Finished, which raises setup.failed for a non-zero exit,
// and setup_finished, by by, with the exit code and the seconds since the
// run began. A run that succeeded clears its window's status. A run that
// had finished already records nothing: its end may come twice, posted
// and spooled. After (report.After) prunes the worktree's old runs.
// Failing to record setup_finished is logged: the end is recorded.
func FinishSetup(tx *sql.Tx, id runs.ID, code int, at time.Time, by actor.Actor, logf Logf) (Result, error) {
	r, w, err := RunWorktree(tx, id)
	if err != nil {
		return Result{}, err
	}
	done, err := runs.Finished(tx, id, code, at, w.Path)
	if err != nil || !done {
		return Result{}, err
	}
	logf.err("recording setup_finished for "+w.Qualified(), log.Record(tx, log.Event{At: at, Kind: log.SetupFinished, Actor: by,
		Task: w.TaskName, TaskID: w.TaskID.Qid(), Repo: w.RepoName,
		Detail: map[string]any{"exit": code, "seconds": at.Sub(r.StartedAt).Round(time.Millisecond).Seconds()}}))
	res := Result{prune: w.ID}
	if code == 0 && r.PaneID != "" {
		if res.Changed, err = SetRunStatus(tx, r.PaneID, status.Change{Status: status.None, SetupRunID: id.Qid(), At: at}, logf); err != nil {
			return Result{}, err
		}
	}
	return res, nil
}
