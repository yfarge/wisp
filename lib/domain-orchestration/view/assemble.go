package view

import (
	"sort"
	"time"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

// Assemble makes an Item per task, sorted (Decision 6). It does no I/O.
// Every rule it shows is its owner's: Assemble only calls them.
func Assemble(f Facts, now time.Time) []Item {
	l := lookups{parents: parentsOf(f.Tasks), windowNames: windowNamesOf(f.Running)}
	items := make([]Item, 0, len(f.Tasks))
	for id := range f.Tasks {
		items = append(items, assembleTask(f, l, id, now))
	}
	sortItems(items)
	return items
}

// lookups are the maps Assemble builds once from Facts, for every task.
type lookups struct {
	parents     map[task.ID]task.ID // each task's parent id, where it has one
	windowNames map[string]string   // every running window's name, by its id
}

// assembleTask makes the Item of one task in f.Tasks.
func assembleTask(f Facts, l lookups, id task.ID, now time.Time) Item {
	t := f.Tasks[id]
	it := Item{
		ID: string(id), Name: t.Name, Session: sessionName(f, t), Folder: t.Folder,
		Outcome: t.About, ParentID: string(t.ParentID), SubTasks: subTaskNames(f.Tasks, l.parents, id),
		DoneReason: t.DoneReason, DoneAt: t.DoneAt,
		Windows: []WindowRow{}, Agents: []AgentRow{},
	}
	if p, ok := f.Tasks[t.ParentID]; ok && t.ParentID != "" {
		it.Parent = p.Name
	}
	windows, live := f.Running[it.Session]
	it.Live = live

	ws := worktreesOf(f, id)
	it.Archived = task.Archived(ws)
	var activity, commit, created time.Time
	it.Repos = make([]RepoRow, 0, len(ws))
	for _, w := range ws {
		activity = latest(activity, w.LastActivity)
		if !it.Live { // Gather reads commits only for tasks not running
			commit = latest(commit, f.LastCommit[w.ID])
		}
		created = latest(created, w.CreatedAt)
		r := repoRow(f, task.Join(w, t), windows)
		it.Gone = it.Gone || r.Gone
		it.OldLayout = it.OldLayout || r.OldLayout
		it.Repos = append(it.Repos, r)
	}
	// Decision 9: commits on every worktree count, archived ones too.
	it.Dormant = !it.Archived && task.Dormant(now, task.DormantAfter, it.Live, activity, commit)

	if n := f.Ports[id]; n != 0 {
		it.Number = n
		it.PortFirst, it.PortLast = ports.Block(n)
	}

	if it.Live {
		for _, w := range windows {
			it.Windows = append(it.Windows, WindowRow{Index: w.Index, Name: w.Name})
		}
		it.Agents = agentRows(f, l.windowNames, id)
	}
	if it.Live && !it.Archived {
		statuses := make([]status.Status, len(it.Agents))
		for i, a := range it.Agents {
			statuses[i] = status.Status(a.Status)
		}
		attention := status.Idle
		if len(statuses) > 0 {
			attention = status.MostUrgent(statuses...)
		}
		it.Attention = string(attention)
	}
	it.Urgency = status.Rank(status.Status(it.Attention))

	switch {
	case len(it.Agents) > 0 && !it.Agents[0].Since.IsZero():
		it.Since = it.Agents[0].Since
	case !latest(activity, commit).IsZero():
		it.Since = latest(activity, commit)
	default:
		it.Since = created
	}

	it.Line = it.Outcome
	if it.Line == "" && len(it.Agents) > 0 && it.Agents[0].Title != "" {
		it.Line, it.LineIsTitle = it.Agents[0].Title, true
	}
	if r, ok := f.Runs[id]; ok {
		it.Run = runRow(r, f.RunOwners)
	}
	return it
}

// runRow is where a task's unfinished run stands, by run's rules: a
// running or undoing run whose owner has stopped, or that has no owner,
// is interrupted (run.Interrupted).
func runRow(r run.Run, owners map[run.ID]bool) RunRow {
	state := string(r.State)
	if run.Interrupted(r, func(run.Owner) (bool, error) { return owners[r.ID], nil }) {
		state = "interrupted"
	}
	return RunRow{
		ID: string(r.ID), DisplayID: r.DisplayID, Workflow: r.Workflow, State: state,
		Activity: r.At(), Reason: r.Reason, Since: r.UpdatedAt,
	}
}

// sessionName is the task's session's tmux name, or the task's name when
// it has no session row (Decision 7).
func sessionName(f Facts, t task.Task) string {
	if s, ok := f.Sessions[t.ID]; ok && s.Name != "" {
		return s.Name
	}
	return t.Name
}

// parentsOf is each task's parent id, for the tasks that have one.
func parentsOf(tasks map[task.ID]task.Task) map[task.ID]task.ID {
	parents := map[task.ID]task.ID{}
	for id, t := range tasks {
		if t.ParentID != "" {
			parents[id] = t.ParentID
		}
	}
	return parents
}

// subTaskNames are the names of the tasks made directly under id, sorted.
func subTaskNames(tasks map[task.ID]task.Task, parents map[task.ID]task.ID, id task.ID) []string {
	names := []string{}
	for _, child := range subtasks.Children(parents, id) {
		names = append(names, tasks[child].Name)
	}
	sort.Strings(names)
	return names
}

// worktreesOf is the task's worktrees that have a row, by repo, then name.
func worktreesOf(f Facts, id task.ID) []worktree.Worktree {
	var ws []worktree.Worktree
	for _, wid := range f.Members[id] {
		if w, ok := f.Worktrees[wid]; ok {
			ws = append(ws, w)
		}
	}
	sort.Slice(ws, func(i, j int) bool {
		a, b := ws[i], ws[j]
		if a.RepoName != b.RepoName {
			return a.RepoName < b.RepoName
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	return ws
}

// repoRow is one worktree's row. windows are its task's session's, where
// its setup window would be.
func repoRow(f Facts, w *task.Worktree, windows []session.RunningWindow) RepoRow {
	return RepoRow{
		ID: string(w.ID), Repo: w.RepoName, RepoURL: w.Repo, Name: w.Name, Address: w.Address(),
		Path: w.Path, Branch: f.Branches[w.ID], Created: w.CreatedAt, Archived: w.Archived,
		Gone: !f.OnDisk[w.ID], OldLayout: f.OldLayout[w.ID],
		Setup: setupRow(f.Setup[w.ID], hasWindow(windows, runs.WindowName(w.RepoName, w.InTask))),
	}
}

// setupRow is where a worktree's setup stands, by runs' rules.
func setupRow(p runs.Probe, windowOpen bool) SetupRow {
	state := runs.StateFrom(p.Latest, p.Locked, windowOpen)
	stale := runs.StaleFrom(p.LastSuccess, p.Hashes)
	row := SetupRow{
		State: state.String(), Running: state == runs.Running, Failed: state.Failed(),
		Stale: stale, Rerun: runs.WantsRerun(state, stale),
	}
	if r := p.Latest; r != nil {
		row.StartedAt, row.Log = r.StartedAt, r.LogPath
		if r.FinishedAt != nil {
			row.FinishedAt = *r.FinishedAt
		}
		if r.ExitCode != nil {
			row.ExitCode = *r.ExitCode
		}
	}
	return row
}

func hasWindow(windows []session.RunningWindow, name string) bool {
	for _, w := range windows {
		if w.Name == name {
			return true
		}
	}
	return false
}

// windowNamesOf is every running session's windows' names, by window id.
func windowNamesOf(running map[string][]session.RunningWindow) map[string]string {
	names := map[string]string{}
	for _, ws := range running {
		for _, w := range ws {
			names[w.ID] = w.Name
		}
	}
	return names
}

// agentRows are the task's panes with a status, most urgent first
// (status.Before; Decision 11), each with its glyph (status.Glyph) and
// its words (status.Describe). A pane's window is named from any running
// session's windows (windowNames), as a pane can sit in a window moved to
// another session; one not found shows its id.
func agentRows(f Facts, windowNames map[string]string, id task.ID) []AgentRow {
	panes := f.Panes[id]
	if len(panes) == 0 {
		return []AgentRow{}
	}
	rows := make([]AgentRow, 0, len(panes))
	for _, p := range panes {
		window := windowNames[p.Window]
		if window == "" {
			window = p.Window
		}
		row := AgentRow{
			Pane: string(p.ID), TmuxPane: p.TmuxPane, Window: window, Harness: p.Agent,
			Status: string(p.Status), Reason: p.Reason, Since: p.StatusSince,
			Glyph: status.Glyph(p.Status, p.Reason), Said: status.Describe(p.Status, p.Reason),
		}
		if p.AgentID != "" {
			c := f.Conversations[p.AgentID]
			row.Title, row.Recap, row.RecapAt = c.Title, c.Recap, c.RecapAt
			row.LastPrompt, row.LastReply = c.LastPrompt, c.LastReply
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		return status.Before(status.Status(a.Status), a.Since, status.Status(b.Status), b.Since)
	})
	return rows
}

// sortItems puts items in the picker's order (Decision 6): archived last;
// then by attention and since, as status.Before orders them; then by name.
// The task's id breaks a tie of names, so the order never depends on map
// order.
func sortItems(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Archived != b.Archived {
			return !a.Archived
		}
		if a.Urgency != b.Urgency || !a.Since.Equal(b.Since) {
			return status.Before(status.Status(a.Attention), a.Since, status.Status(b.Attention), b.Since)
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
