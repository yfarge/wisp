package command

import (
	"fmt"
	"os"
	"strings"
	"time"

	"wisp/pick"
	"wisp/setup"
	"wisp/status"
	"wisp/store"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

// RunInfo is `wisp info [name]`: what the picker leaves out.
func RunInfo(args []string) {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: wisp info [name]")
		os.Exit(1)
	}
	st := openStore()
	defer st.Close()
	w := currentWorkspaceOr(st, args)
	session := w.SessionName()

	row := func(k, v string) { fmt.Printf("%-10s %s\n", k, v) }
	row("workspace", w.Qualified())
	row("repo", w.Repo)
	row("path", w.WorktreePath)
	row("branch", pick.Branch(w.WorktreePath))
	row("created", w.CreatedAt.Local().Format("Jan 2 2006 15:04"))
	row("number", numberLine(w.Number))
	// Missing is recorded only at import; a worktree deleted since is
	// found on disk.
	var state []string
	if w.Archived {
		state = append(state, "archived")
	}
	if w.Missing || !worktree.IsWorktree(w.WorktreePath) {
		state = append(state, "worktree missing")
	}
	if len(state) > 0 {
		row("state", strings.Join(state, ", "))
	}

	if tmux.SessionExists(session) {
		out, _ := tmux.Output("list-windows", "-t", tmux.SessionTarget(session), "-F", "#{window_index}:#{window_name}")
		row("session", session+" (running)")
		row("windows", strings.ReplaceAll(out, "\n", "  "))
	} else {
		row("session", session+" (not running)")
	}

	if state, r := setupStateOf(st, w); r == nil {
		row("setup", "never run by wisp")
	} else {
		s := setupLine(state, r)
		if stale, _ := setup.Stale(st, w); stale {
			s += "; stale (a lockfile changed since)"
		}
		row("setup", s)
		row("setup log", r.LogPath)
	}

	panes, _ := status.SessionPanes(st, w.SessionID)
	for _, p := range panes {
		if p.Status == status.None || p.TmuxPane == "" {
			continue
		}
		a, _ := status.GetAgent(st, p.ID)
		line := fmt.Sprintf("%s %s in %s", p.Agent, status.Describe(p.Status, p.Reason), p.TmuxPane)
		if a.Title != "" {
			line += ": " + a.Title
		}
		row("agent", line)
	}
}

// setupLine describes a setup run in the state setupStateOf gives it.
func setupLine(state setup.State, r *setup.Run) string {
	started := r.StartedAt.Local().Format("Jan 2 15:04:05")
	switch state {
	case setup.Running:
		return "running since " + started
	case setup.Died:
		return "ended without finishing (started " + started + ")"
	}
	took := r.FinishedAt.Sub(r.StartedAt).Round(time.Second)
	ended := r.FinishedAt.Local().Format("Jan 2 15:04")
	if state == setup.Succeeded {
		return fmt.Sprintf("ok in %s, %s", took, ended)
	}
	return fmt.Sprintf("failed (exit %d) after %s, %s", *r.ExitCode, took, ended)
}

// currentWorkspaceOr resolves the named workspace, or the current one.
func currentWorkspaceOr(st *store.Store, args []string) *workspace.Workspace {
	if len(args) == 1 {
		return resolve(st, args[0])
	}
	return currentWorkspace(st)
}

// numberLine shows a workspace's number with the port block the setup
// scripts give it: 10 ports at 20000 + 10 × number.
func numberLine(n int) string {
	if n == 0 {
		return "none yet (given at first setup)"
	}
	base := 20000 + 10*n
	return fmt.Sprintf("%d, ports %d–%d", n, base, base+9)
}
