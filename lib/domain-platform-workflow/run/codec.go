package run

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run/internal/db"
	"wisp/lib/gateway/sqlite"
)

// caller is the caller column's JSON: the actor without its scope, each
// key left out when empty, as worktree's added_by is.
type caller struct {
	Kind    string `json:"kind"`
	Task    string `json:"task,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Pane    string `json:"pane,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
}

// fromRow reads a run's row, without its activities. A NULL reads as the
// zero value. A bad caller, env or time is an error, but a bad ended_at,
// which reads as the zero time.
func fromRow(r db.WorkflowRun) (Run, error) {
	out := Run{
		ID: ID(r.ID), DisplayID: r.DisplayID, Workflow: r.Workflow, Version: int(r.Version),
		TaskID: qid.Qid(r.TaskID), Task: r.Task, State: State(r.State),
		Pivot: int(r.Pivot.Int64), Reason: sqlite.Text(r.Reason), ParkedSeq: int(r.ParkedSeq.Int64), Error: sqlite.Text(r.Error),
		Owner: Owner{PID: int(r.OwnerPid.Int64), Started: sqlite.Text(r.OwnerStarted)},
		Epoch: r.Epoch, Cancel: r.Cancel, Undo: r.Undo, MakesTask: r.MakesTask, EndedAt: sqlite.Time(r.EndedAt),
	}
	if r.Input.Valid {
		out.Input = json.RawMessage(r.Input.String)
	}
	var c caller
	if err := json.Unmarshal([]byte(r.Caller), &c); err != nil {
		return Run{}, fmt.Errorf("run %s: bad caller %q: %w", r.ID, r.Caller, err)
	}
	out.Caller = actor.Actor{Kind: c.Kind, Task: c.Task, TaskID: c.TaskID, Pane: c.Pane, AgentID: c.AgentID}
	if r.Env.Valid {
		if err := json.Unmarshal([]byte(r.Env.String), &out.Env); err != nil {
			return Run{}, fmt.Errorf("run %s: bad env: %w", r.ID, err)
		}
	}
	var err error
	if out.StartedAt, err = sqlite.ParseTime(r.StartedAt); err != nil {
		return Run{}, fmt.Errorf("run %s: bad started_at %q", r.ID, r.StartedAt)
	}
	if out.UpdatedAt, err = sqlite.ParseTime(r.UpdatedAt); err != nil {
		return Run{}, fmt.Errorf("run %s: bad updated_at %q", r.ID, r.UpdatedAt)
	}
	return out, nil
}

func fromRows(rows []db.WorkflowRun) ([]Run, error) {
	var out []Run
	for _, r := range rows {
		run, err := fromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// insertParams is a new run's row. Its display id is its own column, as
// given.
func insertParams(r Run) (db.InsertRunParams, error) {
	c, err := json.Marshal(caller{Kind: r.Caller.Kind, Task: r.Caller.Task, TaskID: r.Caller.TaskID, Pane: r.Caller.Pane,
		AgentID: r.Caller.AgentID})
	if err != nil {
		return db.InsertRunParams{}, err
	}
	var env sql.NullString
	if r.Env != nil {
		b, err := json.Marshal(r.Env)
		if err != nil {
			return db.InsertRunParams{}, err
		}
		env = sqlite.Value(string(b))
	}
	return db.InsertRunParams{
		ID: string(r.ID), DisplayID: r.DisplayID, Workflow: r.Workflow, Version: int64(r.Version),
		TaskID: string(r.TaskID), Task: r.Task, Input: sqlite.NullText(string(r.Input)), Caller: string(c), Env: env,
		State: string(r.State), Pivot: nullInt(r.Pivot), Reason: sqlite.NullText(r.Reason), ParkedSeq: nullInt(r.ParkedSeq),
		Error: sqlite.NullText(r.Error), MakesTask: r.MakesTask, OwnerPid: nullInt(r.Owner.PID), OwnerStarted: sqlite.NullText(r.Owner.Started),
		Epoch: r.Epoch, Cancel: r.Cancel, Undo: r.Undo,
		StartedAt: sqlite.Stamp(r.StartedAt), UpdatedAt: sqlite.Stamp(r.UpdatedAt), EndedAt: sqlite.NullTime(r.EndedAt),
	}, nil
}

// nullInt is n as a nullable column: NULL for 0.
func nullInt(n int) sql.NullInt64 { return sql.NullInt64{Int64: int64(n), Valid: n != 0} }
