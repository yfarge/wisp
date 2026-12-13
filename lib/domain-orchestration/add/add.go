package add

import (
	"time"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

// Name and Version are the workflow's, as runs store them.
const (
	Name    = "add"
	Version = 1
)

// Repo is one repo an add checks out: Repo is its full name
// (github.com/acme/backend), RepoName its short one (backend), Dir its main
// checkout and Path the new worktree's folder. WorktreeID is the id the
// plan gives the worktree.
type Repo struct {
	Repo, RepoName, Dir, Path string
	WorktreeID                worktree.ID
	HasSetup                  bool
}

// Input is what wisp add checked and planned before the run starts.
type Input struct {
	TaskID                task.ID // the task's id; planned when New
	Name, Folder, BaseRef string
	New                   bool
	Parent                task.ID // a new task's parent: the agent's task
	Checked               task.ID // the task the scope table allowed; "" for a new task
	Repos                 []Repo
	Existing              []worktree.ID // members before this add
	Running               bool          // its session ran when planned
	Agent                 bool
	About, Brief          string // Brief: the file's text
	CreatedAt             time.Time
	Logs                  string // the folder setup logs go in (runs.LogDir)
	// TrashDir is the trash a checkout's undo moves the new worktree into,
	// in the tasks folder; "" in a run from before it, whose undo removes
	// the worktree with git worktree remove --force.
	TrashDir string
}

// Plan is Decision 18's table for in: which rows appear depends on New,
// Running, Agent, About, Brief and each repo's HasSetup. It has no pivot:
// until it completes, a failure or a cancel undoes it.
//
// Your add to a stopped task resumes its session; an agent's add keeps it
// stopped, as it found it (keep_stopped), and opens no windows: your
// wisp resume brings the task back, with its setup.
func Plan(in Input) run.Plan {
	var p run.Plan
	step := func(name, repo string) {
		if repo != "" {
			name += ":" + repo
		}
		p.Steps = append(p.Steps, run.Step{Name: name, Args: stepArgs{In: in, Repo: repo}})
	}
	step("records", "")
	step("folder", "")
	for _, r := range in.Repos {
		step("checkout", r.RepoName)
	}
	step("events", "")
	if in.Brief != "" {
		step("brief", "")
	}
	if in.About != "" {
		step("about", "")
	}
	step("settings", "")
	stopped := !in.New && !in.Running
	switch {
	case stopped && in.Agent:
		step("keep_stopped", "")
	case stopped:
		step("resume", "")
	}
	for _, r := range in.Repos {
		if r.HasSetup {
			step("setup", r.RepoName)
		}
	}
	if stopped && in.Agent {
		return p
	}
	step("windows", "")
	for _, r := range in.Repos {
		if r.HasSetup {
			step("setup_window", r.RepoName)
		}
	}
	return p
}

// workflow is add, with s for its steps outside its records.
func workflow(s steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"records":      records(),
		"folder":       folder(),
		"checkout":     checkout(),
		"events":       events(),
		"brief":        brief(),
		"about":        about(),
		"settings":     settings(s),
		"resume":       resume(s),
		"keep_stopped": keepStopped(),
		"setup":        setup(s),
		"windows":      windows(s),
		"setup_window": setupWindow(s),
	}}
}
