package command

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const infoUsage = "usage: wisp info [<task>[/<repo>]]"

// RunInfo is `wisp info [<task>[/<repo>]]`: what the picker leaves out, for
// a task, or one of its worktrees. It shows records from the old layout
// too.
func RunInfo(args []string) error {
	if len(args) > 1 {
		return errs.UsageText(infoUsage)
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	t, err := lookupTarget(st, cfg, name)
	if err != nil {
		return err
	}
	session := t.Task.Name

	row := func(k, v string) { fmt.Printf("%-10s %s\n", k, v) }
	if t.Worktree != nil {
		row("worktree", t.Worktree.Address())
	}
	row("task", t.Task.Name)
	if t.Task.About != "" {
		row("about", t.Task.About)
	}
	if t.Task.DoneReason != "" {
		row("done", fmt.Sprintf("%s (marked %s)", t.Task.DoneReason, t.Task.DoneAt.Local().Format("Jan 2 15:04")))
	}
	parentAndSubTaskRows(st, t.Task, row)
	if t.Task.Folder != "" {
		row("folder", t.Task.Folder)
	}
	number, err := taskNumber(st, t.Task.ID, t.Task.Name)
	if err != nil {
		return err
	}
	row("number", numberLine(number))
	var state []string
	if task.Archived(worktreeRows(t.Members)) {
		state = append(state, "archived")
	}
	if refuseOldLayout(cfg, t) != nil {
		state = append(state, "old layout (wisp migrate moves it)")
	}
	if len(state) > 0 {
		row("state", strings.Join(state, ", "))
	}

	if tmux.SessionExists(session) {
		out, _ := tmux.ListWindows(session, "#{window_index}:#{window_name}")
		row("session", session+" (running)")
		row("windows", strings.ReplaceAll(out, "\n", "  "))
	} else {
		row("session", session+" (not running)")
	}

	for _, w := range t.Worktrees() {
		fmt.Println()
		worktreeInfo(st, w, row)
	}

	var agents []string
	panes, _ := status.SessionPanes(st, t.Task.ID.Qid())
	for _, p := range panes {
		if p.Status == status.None || p.TmuxPane == "" {
			continue
		}
		a, _ := agent.Get(st, p.ID)
		line := fmt.Sprintf("%s %s in %s", p.Agent, status.Describe(p.Status, p.Reason), p.TmuxPane)
		if a.Title != "" {
			line += ": " + a.Title
		}
		agents = append(agents, line)
	}
	if len(agents) > 0 {
		fmt.Println()
		for _, a := range agents {
			row("agent", a)
		}
	}
	return nil
}

// parentAndSubTaskRows shows the task a task was made under, and the tasks
// made directly under it, by name. A read that fails is reported on stderr,
// and info goes on without these rows.
func parentAndSubTaskRows(st *sqlite.Store, t *task.Task, row func(k, v string)) {
	all, err := task.All(st.DB)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: reading sub tasks: %v\n", err)
		return
	}
	parents := map[task.ID]task.ID{}
	for id, x := range all {
		if x.ParentID != "" {
			parents[id] = x.ParentID
		}
	}
	if p, ok := all[t.ParentID]; ok {
		row("parent", p.Name)
	}
	var names []string
	for _, id := range subtasks.Children(parents, t.ID) {
		names = append(names, all[id].Name)
	}
	sort.Strings(names)
	for _, n := range names {
		row("sub task", n)
	}
}

// worktreeInfo shows one repo's worktree in a task.
func worktreeInfo(st *sqlite.Store, w *task.Worktree, row func(k, v string)) {
	row("repo", w.RepoName+" ("+w.Repo+")")
	row("path", w.Path)
	row("branch", worktree.Branch(w.Path))
	row("created", w.CreatedAt.Local().Format("Jan 2 2006 15:04"))
	// Missing is recorded only at import; a worktree deleted since is
	// found on disk.
	if w.Missing || !worktree.IsWorktree(w.Path) {
		row("state", "worktree missing")
	}
	if state, r := setupStateOf(st, w); r == nil {
		row("setup", "never run by wisp")
	} else {
		s := setupLine(state, r)
		if stale, _ := setupruns.Stale(st, setupTarget(w)); stale {
			s += "; stale (a lockfile changed since)"
		}
		row("setup", s)
		row("setup log", r.LogPath)
	}
}

// worktreeRows is each worktree's own record, as task.Archived takes it.
func worktreeRows(ws []*task.Worktree) []worktree.Worktree {
	rows := make([]worktree.Worktree, len(ws))
	for i, w := range ws {
		rows[i] = w.WorktreeRow()
	}
	return rows
}

// setupLine describes a setup run in the state setupStateOf gives it.
func setupLine(state setupruns.State, r *setupruns.Run) string {
	started := r.StartedAt.Local().Format("Jan 2 15:04:05")
	switch state {
	case setupruns.Running:
		return "running since " + started
	case setupruns.Died:
		return "ended without finishing (started " + started + ")"
	}
	took := r.FinishedAt.Sub(r.StartedAt).Round(time.Second)
	ended := r.FinishedAt.Local().Format("Jan 2 15:04")
	if state == setupruns.Succeeded {
		return fmt.Sprintf("ok in %s, %s", took, ended)
	}
	return fmt.Sprintf("failed (exit %d) after %s, %s", *r.ExitCode, took, ended)
}

// numberLine shows a worktree's number with its port block, ports.Block.
func numberLine(n int) string {
	if n == 0 {
		return "none yet (given at first setup)"
	}
	first, last := ports.Block(n)
	return fmt.Sprintf("%d, ports %d–%d", n, first, last)
}
