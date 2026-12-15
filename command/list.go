// command/list.go
package command

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
)

// listTask is a task as wisp list shows it, and wisp list --json prints it.
type listTask struct {
	Name     string     `json:"name"`
	Folder   string     `json:"folder"`
	About    string     `json:"about"` // the one-line outcome, "" when none
	Title    string     `json:"-"`     // the first agent's title, shown when there's no outcome
	Repos    []listRepo `json:"repos"`
	Archived bool       `json:"archived"`
	Live     bool       `json:"live"` // its tmux session is running
	Dormant  bool       `json:"dormant"`
	old      bool       // from the old layout
	gone     bool       // a worktree's folder is gone (view.Item.Gone)
	run      string     // its unfinished run's "<workflow> <state>", "" for none (Decision 28)
}

// listRepo is one repo's worktree in a task.
type listRepo struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Missing bool   `json:"missing"` // its worktree folder is gone
}

const listUsage = "usage: wisp list [--all] [--json]"

// RunList is `wisp list [--all] [--json]`: a row per task, read through
// wispd. Archived tasks show only with --all. Records from the old layout
// show too, marked.
func RunList(args []string) error {
	args, jsonOutput := takeFlag(args, "--json")
	args, all := takeFlag(args, "--all")
	if len(args) > 0 {
		return errs.UsageText(listUsage)
	}

	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	// wispd reads config.toml for itself; list reads it too, as it always
	// has, to print its warnings.
	if _, err := loadConfig(); err != nil {
		return err
	}
	its, err := items(ctx, c, client.ReadBudget)
	if err != nil {
		return err
	}
	tasks := listRows(its, all)
	if jsonOutput {
		return printJSON(tasks)
	}
	printTable(os.Stdout, tasks)
	return nil
}

// listRows is list's table and JSON rows from Items: tasks with worktrees,
// or with none left but an unfinished run, archived ones only with all,
// sorted by name.
func listRows(items []view.Item, all bool) []listTask {
	out := []listTask{}
	for _, it := range items {
		if (len(it.Repos) == 0 && it.Run.State == "") || (it.Archived && !all) {
			continue
		}
		t := listTask{
			Name: it.Name, Folder: it.Folder, About: it.Outcome,
			Repos: []listRepo{}, Archived: it.Archived, Live: it.Live,
			Dormant: it.Dormant, old: it.OldLayout, gone: it.Gone,
		}
		if t.Folder == "" && len(it.Repos) > 0 {
			t.Folder = it.Repos[0].Path
		}
		if it.LineIsTitle {
			t.Title = it.Line
		}
		if it.Run.State != "" {
			t.run = it.Run.Workflow + " " + it.Run.State
		}
		for _, r := range it.Repos {
			t.Repos = append(t.Repos, listRepo{Repo: r.Repo, Path: r.Path, Branch: r.Branch, Missing: r.Gone})
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func printTable(out io.Writer, tasks []listTask) {
	if len(tasks) == 0 {
		fmt.Fprintln(out, "No tasks found.")
		return
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TASK\tREPOS\tOUTCOME\tSTATE\tFOLDER")
	for _, t := range tasks {
		var repos []string
		for _, r := range t.Repos {
			repos = append(repos, r.Repo)
		}
		state := "no session"
		switch {
		case t.gone:
			state = "worktree gone"
		case t.Archived:
			state = "archived"
		case t.Live:
			state = "active"
		case t.Dormant:
			state = "☾ dormant"
		}
		if t.old {
			state += ", old layout"
		}
		if t.run != "" {
			state += ", " + t.run
		}
		folder := t.Folder
		if folder == "" {
			folder = "-"
		}
		repoCell := strings.Join(repos, ", ")
		if repoCell == "" {
			repoCell = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.Name, repoCell, aboutCell(t), state, folder)
	}
	w.Flush()
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// aboutCell is a task's outcome line cut to fit a table column; with none,
// its first agent's title in brackets (the table can't dim), else "-".
func aboutCell(t listTask) string {
	const max = 50
	about := oneLineText(t.About)
	if about == "" {
		if about = oneLineText(t.Title); about != "" {
			about = "(" + about + ")"
		}
	}
	if about == "" {
		return "-"
	}
	if r := []rune(about); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return about
}
