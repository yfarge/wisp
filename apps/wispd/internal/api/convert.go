// Package api is wispd's routes beyond health and version, and turns
// its domain values into the wire's.
package api

import (
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/wire"
)

// TaskOf is a view.Item as the wire's Task. Nil slices stay nil, so the JSON is the Item's.
func TaskOf(it view.Item) wire.Task {
	t := wire.Task{
		ID: it.ID, Name: it.Name, Session: it.Session, Folder: it.Folder, Outcome: it.Outcome,
		Line: it.Line, LineIsTitle: it.LineIsTitle, ParentID: it.ParentID, Parent: it.Parent,
		SubTasks: it.SubTasks, DoneReason: it.DoneReason, DoneAt: it.DoneAt, Live: it.Live,
		Archived: it.Archived, Dormant: it.Dormant, Gone: it.Gone, OldLayout: it.OldLayout,
		Attention: it.Attention, Urgency: it.Urgency, Since: it.Since, Number: it.Number,
		PortFirst: it.PortFirst, PortLast: it.PortLast,
		Run: wire.TaskRun(it.Run),
	}
	if it.Windows != nil {
		t.Windows = make([]wire.TaskWindow, len(it.Windows))
		for i, w := range it.Windows {
			t.Windows[i] = wire.TaskWindow(w)
		}
	}
	if it.Repos != nil {
		t.Repos = make([]wire.TaskRepo, len(it.Repos))
		for i, r := range it.Repos {
			t.Repos[i] = wire.TaskRepo{
				ID: r.ID, Repo: r.Repo, RepoURL: r.RepoURL, Name: r.Name, Address: r.Address,
				Path: r.Path, Branch: r.Branch, Created: r.Created, Archived: r.Archived,
				Gone: r.Gone, OldLayout: r.OldLayout, Setup: wire.TaskSetup(r.Setup),
			}
		}
	}
	if it.Agents != nil {
		t.Agents = make([]wire.TaskAgent, len(it.Agents))
		for i, a := range it.Agents {
			t.Agents[i] = wire.TaskAgent(a)
		}
	}
	return t
}

// RunOf is a run as `wisp workflow` prints it. It leaves out the input, the
// environment and each activity's arguments and output. interrupted makes the
// state "interrupted".
func RunOf(r run.Run, interrupted bool) wire.Run {
	w := wire.Run{
		ID: string(r.ID.Qid()), DisplayID: r.DisplayID, Workflow: r.Workflow, Version: r.Version,
		TaskID: string(r.TaskID), Task: r.Task, State: string(r.State),
		Reason: r.Reason, Error: r.Error, At: r.At(), OwnerPID: r.Owner.PID,
		Caller: wire.Caller{Kind: r.Caller.Kind, Task: r.Caller.Task, TaskID: r.Caller.TaskID, Pane: r.Caller.Pane,
			AgentID: r.Caller.AgentID},
		StartedAt: r.StartedAt, UpdatedAt: r.UpdatedAt, EndedAt: r.EndedAt,
		Activities: []wire.Activity{},
	}
	if interrupted {
		w.State = "interrupted"
	}
	for _, a := range r.Activities {
		w.Activities = append(w.Activities, wire.Activity{
			Seq: a.Seq, Name: a.Name, Kind: string(a.Kind), State: string(a.State),
			Attempts: a.Attempts, Error: a.Error,
		})
	}
	return w
}
