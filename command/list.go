// command/list.go
package command

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/tmux"
	"wisp/pick"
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
	id       task.ID
}

// listRepo is one repo's worktree in a task.
type listRepo struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Missing bool   `json:"missing"` // its worktree folder is gone
}

const listUsage = "usage: wisp list [--all] [--json]"

// RunList is `wisp list [--all] [--json]`: a row per task. Archived tasks
// show only with --all. Records from the old layout show too, marked.
func RunList(args []string) error {
	args, jsonOutput := takeFlag(args, "--json")
	args, all := takeFlag(args, "--all")
	if len(args) > 0 {
		return errs.UsageText(listUsage)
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
	worktrees, err := task.List(st)
	if err != nil {
		return errs.New(errs.Internal, "failed to list tasks: %w", err)
	}
	tasks := listTasks(cfg, worktrees, time.Now())
	abouts, _ := task.Abouts(st)
	for i := range tasks {
		tasks[i].About = abouts[tasks[i].id]
	}
	if items, err := pick.Load(st); err == nil {
		titles := titlesByTask(items)
		for i := range tasks {
			tasks[i].Title = titles[tasks[i].Name]
		}
	}
	tasks = visible(tasks, all)
	if jsonOutput {
		return printJSON(tasks)
	}
	printTable(os.Stdout, tasks)
	return nil
}

// listTasks gathers worktrees into their tasks, sorted by name.
func listTasks(cfg *config.Config, worktrees []*task.Worktree, now time.Time) []listTask {
	var out []listTask
	byID := map[task.ID]int{}
	activity := map[task.ID]time.Time{}
	rows := map[task.ID][]worktree.Worktree{}
	for _, w := range worktrees {
		i, ok := byID[w.TaskID]
		if !ok {
			folder := w.Folder
			if folder == "" {
				folder = w.Path
			}
			out = append(out, listTask{id: w.TaskID, Name: w.SessionName(), Folder: folder, Live: tmux.SessionExists(w.SessionName())})
			i = len(out) - 1
			byID[w.TaskID] = i
		}
		t := &out[i]
		t.Repos = append(t.Repos, listRepo{Repo: w.RepoName, Path: w.Path, Branch: worktree.Branch(w.Path), Missing: !worktree.IsWorktree(w.Path)})
		rows[w.TaskID] = append(rows[w.TaskID], w.WorktreeRow())
		t.old = t.old || isOldLayout(cfg, w)
		latest := w.LastActivity
		if !t.Live && !w.Archived {
			if c := worktree.LastCommit(w.Path); c.After(latest) {
				latest = c
			}
		}
		if latest.After(activity[w.TaskID]) {
			activity[w.TaskID] = latest
		}
	}
	for id, i := range byID {
		t := &out[i]
		t.Archived = task.Archived(rows[id])
		t.Dormant = !t.Archived && task.Dormant(now, task.DormantAfter, t.Live, activity[id], time.Time{})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// visible drops archived tasks unless all.
func visible(tasks []listTask, all bool) []listTask {
	out := []listTask{}
	for _, t := range tasks {
		if all || !t.Archived {
			out = append(out, t)
		}
	}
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
		missing := false
		for _, r := range t.Repos {
			repos = append(repos, r.Repo)
			missing = missing || r.Missing
		}
		state := "no session"
		switch {
		case missing:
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
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.Name, strings.Join(repos, ", "), aboutCell(t), state, t.Folder)
	}
	w.Flush()
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// titlesByTask is each task's first agent's conversation title, in the
// order the picker lists agents; tasks with none are left out.
func titlesByTask(items []*pick.Item) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		if len(it.Agents) > 0 && it.Agents[0].Title != "" {
			out[it.Key] = it.Agents[0].Title
		}
	}
	return out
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
