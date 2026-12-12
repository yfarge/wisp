package remove

import (
	"context"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
)

// Name and Version are the workflow's, as runs store them.
const (
	Name    = "remove"
	Version = 1
)

// Target is one worktree a remove takes, as wisp remove reads it before
// anything changes:
//   - Worktree: its record, with who added it, and Missing set when its
//     folder holds no worktree now;
//   - Address: how commands name it, <task>/<repo>;
//   - RepoDir: the repo's main checkout, which git forgets it in ("" when
//     not found);
//   - Branch: its branch, for --delete-branch ("" when git no longer
//     records it, or not asked);
//   - TeardownDir: the folder teardown runs in, the worktree while it's
//     there;
//   - Teardown and Env: the teardown commands, each global then repo, and
//     their variables;
//   - Logs: its setup logs and lock file (runs.LogFiles), read while its
//     setup runs are recorded.
type Target struct {
	Worktree                     worktree.Worktree
	Address                      string
	RepoDir, Branch, TeardownDir string
	Teardown                     []string
	Env                          scripts.Env
	Logs                         []string
}

// Input is what wisp remove checked and read before the run starts:
//   - Folder: the task's folder, "" for a record of the old layout, whose
//     folder is its worktree, and for a folder outside the tasks folder
//     and the old root, which wisp never deletes;
//   - Session: the name of the task's tmux session, which wisp finds by
//     the task's id; Running says it ran when planned;
//   - TrashDir: the trash the worktrees move into, in the folder (the
//     tasks folder or the old root) that holds them, the only place wisp
//     deletes; PurgeLog is the purge's log, which a line names;
//   - Others: every other task's worktree paths, which the task's folder
//     keeps if it holds one.
type Input struct {
	TaskID                             task.ID
	Task, Folder                       string
	Session                            string
	Running                            bool
	TaskGoes                           bool // these are its last worktrees
	Number                             int  // its port block's number, read before it's freed
	Targets                            []Target
	Force, AllowUnpushed, DeleteBranch bool
	TrashDir, PurgeLog                 string
	BaseRef                            string
	Others                             []string
}

// Steps are what stays in wisp's command until the daemon (Decision 16).
// Each checks the policy first, as the caller ctx carries, and refuses
// with no caller.
type Steps struct {
	// CaptureSnapshot saves the task's running session, so ResumeSession
	// can rebuild it as it was. stop takes one only when the session
	// stops, as the task goes: only that undo needs it.
	CaptureSnapshot func(ctx context.Context, taskID task.ID) error
	// ResumeSession rebuilds the task's stopped session from its
	// snapshot, as wisp resume does.
	ResumeSession func(ctx context.Context, taskID task.ID) error
	// OpenRepoWindows opens a repo's windows in the task's running
	// session again.
	OpenRepoWindows func(ctx context.Context, taskID task.ID, repo string) error
	// Purge starts emptying the trash in the background (wisp _purge).
	// The purge activity checks worktree/remove on each worktree first.
	Purge func(ctx context.Context) error
}

// Plan is Decision 19's table for in: teardown and the trash per repo,
// then git forgets each worktree, their branches go (--delete-branch) and
// their setup logs; when the task goes, its listeners stop and its folder
// goes; the purge starts; and last, the worktrees' records go. Its pivot
// is the first trash: until then a failure or a cancel undoes it, and
// brings the session or the repos' windows back; after it, a failure
// parks it.
//
// The records go last because every step checks the caller's scope, which
// is worked out again from the records before each: once an agent's sub
// task's records are gone, the task is no longer in the agent's scope,
// and a step after them would be refused.
func Plan(in Input) run.Plan {
	var p run.Plan
	step := func(name, repo string) {
		if repo != "" {
			name += ":" + repo
		}
		p.Steps = append(p.Steps, run.Step{Name: name, Args: stepArgs{In: in, Repo: repo}})
	}
	each := func(name string) {
		for _, t := range in.Targets {
			step(name, t.Worktree.RepoName)
		}
	}
	each("teardown")
	step("stop", "")
	each("trash")
	if len(in.Targets) > 0 {
		p.Pivot = "trash:" + in.Targets[0].Worktree.RepoName
	}
	each("forget")
	if in.DeleteBranch {
		each("branch")
	}
	each("logs")
	if in.TaskGoes {
		step("listeners", "")
		if in.Folder != "" {
			step("folder", "")
		}
	}
	step("purge", "")
	each("records")
	return p
}

// Workflow is remove, with s for the steps that stay in wisp's command.
func Workflow(s Steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"teardown":  teardown(),
		"stop":      stop(s),
		"trash":     trashIt(),
		"forget":    forget(),
		"branch":    branch(),
		"logs":      logs(),
		"records":   records(),
		"listeners": listeners(),
		"folder":    folder(),
		"purge":     purge(s),
	}}
}
