package command

import (
	"errors"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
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

// fromWire turns a reply's *wire.Error back into the typed error it came
// from. Codes wisp knows keep their code and text. Others, not_owner and
// api_mismatch included, become internal, said to come from wispd.
func fromWire(err error) error {
	var we *wire.Error
	if !errors.As(err, &we) {
		return err
	}
	// A usage line prints as it is, as the command's own would.
	if we.Code == string(errs.Usage) && strings.HasPrefix(we.Message, "usage: ") {
		return errs.UsageText(we.Message)
	}
	for _, c := range errs.Codes() {
		if string(c) == we.Code {
			return errs.New(c, "%s", we.Message)
		}
	}
	return errs.New(errs.Internal, "wispd: %s", we.Message)
}
