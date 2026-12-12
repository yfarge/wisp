package command

import (
	"errors"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// itemOf is view.Item from the wire's Task: the same fields.
func itemOf(t wire.Task) view.Item {
	it := view.Item{
		ID: t.ID, Name: t.Name, Session: t.Session, Folder: t.Folder, Outcome: t.Outcome,
		Line: t.Line, LineIsTitle: t.LineIsTitle, ParentID: t.ParentID, Parent: t.Parent,
		SubTasks: t.SubTasks, DoneReason: t.DoneReason, DoneAt: t.DoneAt, Live: t.Live,
		Archived: t.Archived, Dormant: t.Dormant, Gone: t.Gone, OldLayout: t.OldLayout,
		Attention: t.Attention, Urgency: t.Urgency, Since: t.Since, Number: t.Number,
		PortFirst: t.PortFirst, PortLast: t.PortLast,
		Run: view.RunRow(t.Run),
	}
	if t.Windows != nil {
		it.Windows = make([]view.WindowRow, len(t.Windows))
		for i, w := range t.Windows {
			it.Windows[i] = view.WindowRow(w)
		}
	}
	if t.Repos != nil {
		it.Repos = make([]view.RepoRow, len(t.Repos))
		for i, r := range t.Repos {
			it.Repos[i] = view.RepoRow{
				ID: r.ID, Repo: r.Repo, RepoURL: r.RepoURL, Name: r.Name, Address: r.Address,
				Path: r.Path, Branch: r.Branch, Created: r.Created, Archived: r.Archived,
				Gone: r.Gone, OldLayout: r.OldLayout, Setup: view.SetupRow(r.Setup),
			}
		}
	}
	if t.Agents != nil {
		it.Agents = make([]view.AgentRow, len(t.Agents))
		for i, a := range t.Agents {
			it.Agents[i] = view.AgentRow(a)
		}
	}
	return it
}

// runOf is a run.Run from the wire's Run, and whether wispd found it
// interrupted. Its state is the run's own, so an interrupted run reads as
// running or undoing. It holds only what the wire carries: no input, env or
// activity arguments.
func runOf(w wire.Run) (run.Run, bool) {
	state, interrupted := run.State(w.State), w.State == "interrupted"
	if interrupted {
		state = run.Running
		for _, a := range w.Activities {
			if a.State == string(activity.Undone) {
				state = run.Undoing
			}
		}
	}
	r := run.Run{
		DisplayID: w.DisplayID, Workflow: w.Workflow, Version: w.Version, Task: w.Task,
		Caller: actor.Actor{Kind: w.Caller.Kind, Task: w.Caller.Task, TaskID: w.Caller.TaskID, Pane: w.Caller.Pane},
		State:  state, Reason: w.Reason, Error: w.Error, Owner: run.Owner{PID: w.OwnerPID},
		StartedAt: w.StartedAt, UpdatedAt: w.UpdatedAt, EndedAt: w.EndedAt,
	}
	if id, err := qid.ParseOf[qid.Run](w.ID); err == nil {
		r.ID = id
	}
	if id, err := qid.Parse(w.TaskID); err == nil {
		r.TaskID = id
	}
	for _, a := range w.Activities {
		r.Activities = append(r.Activities, activity.Row{
			Seq: a.Seq, Name: a.Name, Kind: activity.Kind(a.Kind),
			State: activity.State(a.State), Attempts: a.Attempts, Error: a.Error,
		})
	}
	return r, interrupted
}

// fromWire turns a reply's *wire.Error back into the typed error it came
// from. Codes wisp knows keep their code and text. Others, not_owner and
// api_mismatch included, become internal, said to come from wispd.
func fromWire(err error) error {
	var we *wire.Error
	if !errors.As(err, &we) {
		return err
	}
	for _, c := range errs.Codes() {
		if string(c) == we.Code {
			return errs.New(c, "%s", we.Message)
		}
	}
	return errs.New(errs.Internal, "wispd: %s", we.Message)
}
