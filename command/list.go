// command/list.go
package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"

	"ws/tmux"
	"ws/workspace"
)

type listEntry struct {
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	TmuxActive bool   `json:"tmux_active"`
}

func RunList(args []string) {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}

	st := openStore()
	defer st.Close()
	workspaces, err := workspace.List(st)
	if err != nil {
		fatal("failed to list workspaces: %v", err)
	}

	entries := make([]listEntry, 0, len(workspaces))
	for _, ws := range workspaces {
		sessionName := ws.SessionName()
		entry := listEntry{
			Name:       ws.Name,
			Repo:       ws.Repo,
			Branch:     detectBranch(ws.WorktreePath),
			Path:       ws.WorktreePath,
			TmuxActive: tmux.SessionExists(sessionName),
		}
		entries = append(entries, entry)
	}

	if jsonOutput {
		printJSON(entries)
	} else {
		printTable(entries)
	}
}

func detectBranch(wtPath string) string {
	out, err := exec.Command("git", "-C", wtPath, "branch", "--show-current").Output()
	if err != nil {
		return "(unknown)"
	}
	return strings.TrimSpace(string(out))
}

func printTable(entries []listEntry) {
	if len(entries) == 0 {
		fmt.Println("No workspaces found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tREPO\tBRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Name, e.Repo, e.Branch, e.Path, status)
	}
	w.Flush()
}

func printJSON(entries []listEntry) {
	if entries == nil {
		entries = []listEntry{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(entries)
}
