package command

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"wt/internal/config"
	"wt/internal/tmux"
)

type worktreeEntry struct {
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

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	entries, err := scanWorktrees(cfg.WorktreeDir)
	if err != nil {
		fatal("failed to scan worktrees: %v", err)
	}

	if jsonOutput {
		printJSON(entries)
	} else {
		printTable(entries)
	}
}

func scanWorktrees(dir string) ([]worktreeEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var entries []worktreeEntry
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		name := de.Name()
		fullPath := filepath.Join(dir, name)
		active := tmux.SessionExists(name)
		entries = append(entries, worktreeEntry{
			Branch:     name,
			Path:       fullPath,
			TmuxActive: active,
		})
	}
	return entries, nil
}

func printTable(entries []worktreeEntry) {
	if len(entries) == 0 {
		fmt.Println("No worktrees found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "BRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.Branch, e.Path, status)
	}
	w.Flush()
}

func printJSON(entries []worktreeEntry) {
	if entries == nil {
		entries = []worktreeEntry{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(entries)
}
