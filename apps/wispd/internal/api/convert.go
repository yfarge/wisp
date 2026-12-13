// Package api is wispd's routes beyond health and version, and turns
// its domain values into the wire's.
package api

import (
	"wisp/lib/domain-orchestration/view"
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
