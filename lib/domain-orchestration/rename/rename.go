package rename

import (
	"context"
	"io"
	"strings"

	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

// Name and Version are the workflow's, as runs store them.
const (
	Name    = "rename"
	Version = 1
)

// Move is one worktree of the task: its record, its repo's name, the
// repo's main checkout ("" when it isn't a git worktree, which git needn't
// follow), where it is and where it goes, and whether wisp rename
// --branch renames its branch.
type Move struct {
	Worktree     worktree.ID `json:"worktree"`
	Repo         string      `json:"repo"` // its repo's name
	RepoDir      string      `json:"repo_dir,omitempty"`
	From         string      `json:"from"`
	To           string      `json:"to"`
	RenameBranch bool        `json:"rename_branch,omitempty"`
}

// Input is what wisp rename planned, once every collision was checked:
// the task, its worktrees' name now and after, the name the task and its
// session take (NewSession: <repo>/<new> for a lone worktree), its folder
// now and after, beside it, and each worktree's move. Every step reads it
// from the run (activity.Call.Input).
type Input struct {
	TaskID     task.ID `json:"task_id"`
	OldName    string  `json:"old_name"`
	NewName    string  `json:"new_name"`
	NewSession string  `json:"new_session"`
	OldFolder  string  `json:"old_folder"`
	NewFolder  string  `json:"new_folder"`
	Moves      []Move  `json:"moves"`
}

// oldSession is the name the task and its session have before the
// rename: NewSession with the old name in place of the new.
func (in Input) oldSession() string {
	return strings.TrimSuffix(in.NewSession, in.NewName) + in.OldName
}

// steps are what the rename's activities do outside its records, folder
// and git: linking Claude's folders, and the rename hooks. Each checks
// task/rename first, as the caller ctx carries, and refuses with no
// caller; each says what failed on out, the run's lines. Tests stand in
// for them.
type steps struct {
	// LinkConversations links Claude's folders for the task's
	// conversations started in from to their place in to, so Claude
	// finds them there.
	LinkConversations func(ctx context.Context, taskID task.ID, from, to string, out io.Writer) error
	// RunRenameHooks runs the after-worktree-rename hooks in each of the
	// task's worktrees, with WISP_OLD_NAME.
	RunRenameHooks func(ctx context.Context, taskID task.ID, oldName string, out io.Writer) error
}

// Plan moves the task's folder, tells git where its worktrees went, and
// renames its records (the pivot), then renames each branch --branch
// asked for, links Claude's folders and runs the rename hooks. Until the
// records are renamed a failure or a cancel undoes it: the folder goes
// back and git is told. After, every step is best effort: a failure is a
// warning. Its steps read the run's Input; a branch step's args name its
// repo.
func Plan(in Input) run.Plan {
	p := run.Plan{Pivot: "records"}
	for _, name := range []string{"move", "repair", "records"} {
		p.Steps = append(p.Steps, run.Step{Name: name})
	}
	for _, mv := range in.Moves {
		if mv.RenameBranch {
			p.Steps = append(p.Steps, run.Step{Name: "branch:" + mv.Repo, Args: branchArgs{Repo: mv.Repo}})
		}
	}
	for _, name := range []string{"links", "hooks"} {
		p.Steps = append(p.Steps, run.Step{Name: name})
	}
	return p
}

// workflow is rename, with s for its steps.
func workflow(s steps) run.Workflow {
	return run.Workflow{Name: Name, Version: Version, Activities: map[string]activity.Def{
		"move":    move(),
		"repair":  repair(),
		"records": records(),
		"branch":  branch(),
		"links":   links(s),
		"hooks":   hooks(s),
	}}
}
