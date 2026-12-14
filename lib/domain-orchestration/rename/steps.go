package rename

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	repoconfig "wisp/lib/domain-repo/config"
	setupconfig "wisp/lib/domain-setup/config"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

// Config is what rename reads of config.toml: each domain's section it
// needs. wispd reads it for each request, and converts it from its own.
type Config struct {
	Task  taskconfig.Section
	Repo  repoconfig.Section
	Setup setupconfig.Section
}

// Deps are what the rename's activities work with: the store, the config,
// and Logf, for bookkeeping that failed and doesn't fail the rename.
type Deps struct {
	Store  *sqlite.Store
	Config Config
	Logf   func(format string, args ...any)
}

// Workflow is rename, its activities working with d. Once a run
// completes, its Completed says how to bring the task back.
func Workflow(d Deps) run.Workflow {
	w := workflow(d.steps())
	w.Completed = completed
	return w
}

// completed is what follows a rename that completed, wherever it ran: it
// says on stdout how to bring the task back under its new name, as wisp
// rename did once its run ended.
func completed(_ context.Context, _ *sqlite.Store, r run.Run, out, stdout io.Writer) {
	var in Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		fmt.Fprintf(out, "wisp: warning: reading the rename's input: %v\n", err)
		return
	}
	fmt.Fprintf(stdout, "wisp: bring it back with wisp resume %s\n", in.NewName)
}

func (d Deps) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

// steps are the rename's steps, done for real.
func (d Deps) steps() steps {
	st := d.Store
	return steps{
		// LinkConversations links Claude's folders for the task's
		// conversations started in from to their place in to
		// (claude.LinkConversations), warning on out of each link it
		// couldn't make. Best effort: with no conversation read, no folder
		// is linked.
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to string, out io.Writer) error {
			if err := check.CheckWhy(ctx, check.Rename, string(taskID)); err != nil {
				return err
			}
			transcripts, err := conversation.TranscriptsOf(st.DB, taskID.Qid())
			if err != nil {
				d.logf("reading %s's conversations to link them: %v", taskID.DisplayID(), err)
			}
			if err := claude.LinkConversations(transcripts, from, to); err != nil {
				for line := range strings.SplitSeq(err.Error(), "\n") {
					fmt.Fprintf(out, "wisp: warning: %s\n", line)
				}
			}
			return nil
		},
		// RunRenameHooks runs the after-worktree-rename hooks, the global
		// ones then the repo's, in each of the task's worktrees, renamed,
		// with WISP_OLD_NAME (runs.RunRenameHooks): with no terminal, so
		// they never read one, and a Ctrl-C past the pivot doesn't stop
		// them. A hook that fails is a warning on out, and the others run.
		RunRenameHooks: func(ctx context.Context, taskID task.ID, oldName string, out io.Writer) error {
			if err := check.CheckWhy(ctx, check.Rename, string(taskID)); err != nil {
				return err
			}
			ms, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			number, err := ports.Number(st.DB, taskID.Qid())
			if err != nil {
				d.logf("reading %s's number for its rename hooks: %v", taskID.DisplayID(), err)
			}
			for _, w := range ms {
				global, own := scripts.Resolve(runs.RenameHook, d.Config.Repo.Hooks, d.Config.Repo.RepoHooks(w.Repo))
				target := runs.TeardownTarget{Worktree: w.WorktreeRow(), TaskID: taskID.Qid(), Dir: w.Path,
					Commands: append(append([]string{}, global...), own...),
					Env: scripts.Env{Name: w.Name, Repo: w.Repo, WorktreePath: w.Path, SessionName: w.SessionName(),
						Exec: d.Config.Setup.Exec, Number: number, TaskQID: string(w.TaskID), TaskDisplayID: w.TaskID.DisplayID()}}
				if err := runs.RunRenameHooks(ctx, target, oldName, w.Name, out); err != nil {
					return err
				}
			}
			return nil
		},
	}
}
