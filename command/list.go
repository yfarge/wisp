// command/list.go
package command

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"wisp/pick"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

type listEntry struct {
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	TmuxActive bool   `json:"tmux_active"`
	Number     int    `json:"number,omitempty"`
	Archived   bool   `json:"archived"`
	Dormant    bool   `json:"dormant"`
	Missing    bool   `json:"missing"` // its worktree folder is gone
}

// RunList is `wisp list [--all] [--json]`. Archived workspaces show only
// with --all.
func RunList(args []string) {
	args, jsonOutput := takeFlag(args, "--json")
	args, all := takeFlag(args, "--all")
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: wisp list [--all] [--json]")
		os.Exit(1)
	}

	st := openStore()
	defer st.Close()
	workspaces, err := workspace.List(st)
	if err != nil {
		fatal("failed to list workspaces: %v", err)
	}

	now := time.Now()
	entries := make([]listEntry, 0, len(workspaces))
	for _, ws := range workspaces {
		live := tmux.SessionExists(ws.SessionName())
		var commit time.Time
		if !live && !ws.Archived {
			commit = pick.LastCommit(ws.WorktreePath)
		}
		entries = append(entries, listEntry{
			Name:       ws.Name,
			Repo:       ws.Repo,
			Branch:     pick.Branch(ws.WorktreePath),
			Path:       ws.WorktreePath,
			TmuxActive: live,
			Number:     ws.Number,
			Archived:   ws.Archived,
			Dormant:    !ws.Archived && workspace.Dormant(now, workspace.DormantAfter, live, ws.LastActivity, commit),
			Missing:    !worktree.IsWorktree(ws.WorktreePath),
		})
	}
	entries = visible(entries, all)
	if jsonOutput {
		printJSON(entries)
	} else {
		printTable(os.Stdout, entries)
	}
}

// visible drops archived workspaces unless all.
func visible(entries []listEntry, all bool) []listEntry {
	out := []listEntry{}
	for _, e := range entries {
		if all || !e.Archived {
			out = append(out, e)
		}
	}
	return out
}

func printTable(out io.Writer, entries []listEntry) {
	if len(entries) == 0 {
		fmt.Fprintln(out, "No workspaces found.")
		return
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tREPO\tBRANCH\tPATH\tSTATE")
	for _, e := range entries {
		state := "no session"
		switch {
		case e.Missing:
			state = "worktree gone"
		case e.Archived:
			state = "archived"
		case e.TmuxActive:
			state = "active"
		case e.Dormant:
			state = "☾ dormant"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Name, e.Repo, e.Branch, e.Path, state)
	}
	w.Flush()
}

func printJSON(entries []listEntry) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(entries)
}
