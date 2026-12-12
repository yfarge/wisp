package add

import (
	"context"
	"io"
	"time"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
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

// Steps are what stays in wisp's command until the daemon (Decision 16):
// opening a session's layout, rebuilding a stopped session, and the task's
// Claude settings. Each checks the policy first, as the caller ctx
// carries.
type Steps struct {
	// Settings writes the task's .claude/settings.json in folder. A file
	// it can't write is a warning on out, not an error.
	Settings func(ctx context.Context, taskID task.ID, folder string, out io.Writer) error
	// OpenSession opens a new task's session and its windows; setupRuns
	// are the setup runs by repo name, for the windows that wait for setup.
	OpenSession func(ctx context.Context, in Input, setupRuns map[string]int64) error
	// OpenRepoWindows opens one repo's windows in the task's running
	// session; setupRun is its setup run, 0 for none.
	OpenRepoWindows func(ctx context.Context, in Input, repo string, setupRun int64) error
	// ResumeSession brings your stopped task back, as wisp resume does:
	// it unarchives the task, records task_resumed (with ctx's run), and
	// rebuilds its session. A checked activity has no transaction of its
	// own, so these writes are the command's. It reports whether it did
	// that: a session of the task running already is left as it is, and
	// resumed is false. When it fails after it unarchived the task,
	// resumed is true, so the caller can put the task back.
	ResumeSession func(ctx context.Context, taskID task.ID) (resumed bool, err error)
	// OpenSetupWindow opens the repo's setup window, which runs setupRun.
	OpenSetupWindow func(ctx context.Context, in Input, repo string, setupRun int64) error
	// InTx runs f in one transaction of wisp's database, for the add to
	// the task taskID, and commits it when f returns nil: a checked
	// activity has no transaction of its own. It checks task/add-repo on
	// the task first; what f calls checks its own key.
	InTx func(ctx context.Context, taskID task.ID, f func(tx sqlite.Tx) error) error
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

// Workflow is add, with s for the steps that stay in wisp's command.
func Workflow(s Steps) run.Workflow {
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
		"setup":        setup(),
		"windows":      windows(s),
		"setup_window": setupWindow(s),
	}}
}
