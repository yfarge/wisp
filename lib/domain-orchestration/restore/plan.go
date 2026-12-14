package restore

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"

	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is what the plan reads of config.toml: where tasks' folders
// are. wispd reads it for each request, and converts it from its own.
type Config struct {
	Task taskconfig.Section
}

// Plan is what wisp resume --all restores: the tasks whose sessions tmux
// lost, most recently active first, each resumed in a resume run of its
// own, and why each other one is skipped.
type Plan struct {
	Tasks   []Task
	Skipped []string
}

// Task is a task the plan restores: its id, and its name, which its
// resume names.
type Task struct {
	ID   task.ID
	Name string
}

// PlanOf is wisp resume --all's plan, as ctx's caller, which must be
// allowed to resume any task (task/resume, no task): an agent's is
// refused. It reads the restorable tasks once (Restorable). A task a
// parked run holds, or a run a live process runs (alive), is skipped,
// saying so (SkipLine); one a run cut short holds stays, for its resume
// to finish that run first. A task in the old layout is skipped until
// wisp migrate moves it. The skipped are said in that order: a gone
// worktree's first, then the held, then the old layout's.
func PlanOf(ctx context.Context, st *sqlite.Store, cfg Config, alive func(run.Owner) (bool, error)) (Plan, error) {
	if err := check.Check(ctx, "task", "resume", check.Facts{}); err != nil {
		return Plan{}, err
	}
	snaps, ws, skipped := Restorable(st)
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return Plan{}, err
	}
	held := map[string]string{}
	for sid, members := range ws {
		h, ok := unfinished[qid.Qid(sid)]
		switch {
		case !ok:
		case h.State == run.Parked:
			held[sid] = SkipLine(members[0].SessionName(), &run.ParkedError{Run: h, Held: true})
		case !run.Interrupted(h, alive):
			held[sid] = SkipLine(members[0].SessionName(), &run.BusyError{Holder: h})
		}
	}
	for _, sid := range slices.Sorted(maps.Keys(held)) {
		skipped = append(skipped, held[sid])
		delete(snaps, qid.Qid(sid))
		delete(ws, sid)
	}
	// Records from the old layout come back once wisp migrate moves them.
	var old []string
	for sid, members := range ws {
		t := task.Target{Task: &task.Task{Name: members[0].SessionName()}, Members: members}
		if err := t.RefuseOldLayout(cfg.Task.TasksDir); err != nil {
			old = append(old, err.Error())
			delete(snaps, qid.Qid(sid))
			delete(ws, sid)
		}
	}
	sort.Strings(old)
	p := Plan{Skipped: append(skipped, old...)}
	for _, sid := range snapshot.Order(snaps) {
		p.Tasks = append(p.Tasks, Task{ID: task.ID(sid), Name: ws[string(sid)][0].TaskName})
	}
	return p, nil
}

// Restorable lists the sessions that were running when tmux died: they
// have a snapshot from the server that died last, weren't stopped or
// archived, and aren't running now, with their snapshots and worktrees,
// by task, and why it skips each whose worktree is gone.
func Restorable(st *sqlite.Store) (map[qid.Qid]snapshot.Snapshot, map[string][]*task.Worktree, []string) {
	sessions, _ := session.All(st)
	saved, _ := snapshot.All(st)
	current, _ := tmux.DisplayMessage("", "#{start_time}")
	lastDead := snapshot.LastDeadServer(saved, current)
	all, _ := task.List(st)
	byTask := map[task.ID][]*task.Worktree{}
	for _, w := range all {
		byTask[w.TaskID] = append(byTask[w.TaskID], w)
	}
	snaps := map[qid.Qid]snapshot.Snapshot{}
	ws := map[string][]*task.Worktree{}
	var skipped []string
	for _, s := range sessions {
		snap, ok := saved[s.ID]
		listed := byTask[task.ID(s.ID)]
		if !ok || s.Stopped || snap.Server != lastDead || len(listed) == 0 || task.Archived(rows(listed)) {
			continue
		}
		w := listed[0] // any of them: they share the task's session name
		if tmux.SessionExists(s.Name) || tmux.SessionWithID(string(s.ID)) != "" {
			continue // running, perhaps under a name you gave it in tmux
		}
		members, _ := task.Members(st, task.ID(s.ID))
		if gone := resume.GoneWorktrees(members); gone != "" {
			skipped = append(skipped, w.SessionName()+": worktree gone ("+gone+")")
			continue
		}
		snaps[s.ID] = snap
		ws[string(s.ID)] = members
	}
	return snaps, ws, skipped
}

// SkipLine says why the task name is skipped, for err. The busy, parked
// and conflict errors already start with the task's name; any other
// error doesn't.
func SkipLine(name string, err error) string {
	if strings.HasPrefix(err.Error(), name+" ") {
		return err.Error()
	}
	return name + ": " + err.Error()
}

// rows is each worktree's own record, as task.Archived takes it.
func rows(ws []*task.Worktree) []worktree.Worktree {
	out := make([]worktree.Worktree, len(ws))
	for i, w := range ws {
		out[i] = w.WorktreeRow()
	}
	return out
}
