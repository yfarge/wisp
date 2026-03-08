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
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	TmuxActive bool   `json:"tmux_active"`
}

func RunList(args []string) {
	jsonOutput := false
	showAll := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--all":
			showAll = true
		}
	}

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	var entries []worktreeEntry

	if showAll {
		entries, err = scanAllRepos(cfg.WorktreeDir)
	} else {
		repoName, repoErr := config.DetectRepoName()
		if repoErr != nil {
			fatal("%v", repoErr)
		}
		entries, err = scanRepoWorktrees(cfg.WorktreeDir, repoName)
	}
	if err != nil {
		fatal("failed to scan worktrees: %v", err)
	}

	if jsonOutput {
		printJSON(entries)
	} else if showAll {
		printAllTable(entries)
	} else {
		printTable(entries)
	}
}

func scanRepoWorktrees(baseDir, repoName string) ([]worktreeEntry, error) {
	repoDir := filepath.Join(baseDir, repoName)
	dirEntries, err := os.ReadDir(repoDir)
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
		fullPath := filepath.Join(repoDir, name)
		active := tmux.SessionExists(repoName + "/" + name)
		entries = append(entries, worktreeEntry{
			Branch:     name,
			Path:       fullPath,
			TmuxActive: active,
		})
	}
	return entries, nil
}

func scanAllRepos(baseDir string) ([]worktreeEntry, error) {
	repoDirs, err := os.ReadDir(baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var entries []worktreeEntry
	for _, repoDE := range repoDirs {
		if !repoDE.IsDir() {
			continue
		}
		repoName := repoDE.Name()
		repoDir := filepath.Join(baseDir, repoName)

		branchDirs, err := os.ReadDir(repoDir)
		if err != nil {
			continue
		}

		for _, de := range branchDirs {
			if !de.IsDir() {
				continue
			}
			name := de.Name()
			fullPath := filepath.Join(repoDir, name)
			active := tmux.SessionExists(repoName + "/" + name)
			entries = append(entries, worktreeEntry{
				Repo:       repoName,
				Branch:     name,
				Path:       fullPath,
				TmuxActive: active,
			})
		}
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

func printAllTable(entries []worktreeEntry) {
	if len(entries) == 0 {
		fmt.Println("No worktrees found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REPO\tBRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Repo, e.Branch, e.Path, status)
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
