package command

import (
	"context"
	"fmt"
	"os"

	"wisp/config"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/rename"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

// renameSteps fills the rename workflow's Steps: what stays in wisp's
// command until the daemon (Decision 16), because it shares code with
// wisp migrate and wisp setup. Each checks task/rename first, as the
// run's caller ctx carries, and refuses with no caller.
func renameSteps(st *sqlite.Store, cfg *config.Config) rename.Steps {
	return rename.Steps{
		// LinkConversations links Claude's folders for the task's
		// conversations started in from to their place in to. Best
		// effort: with no conversation read, no folder is linked.
		LinkConversations: func(ctx context.Context, taskID task.ID, from, to string) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Rename, string(taskID)); err != nil {
				return err
			}
			transcripts, _ := conversation.TranscriptsOf(st.DB, taskID.Qid())
			linkClaudeProjects(transcripts, from, to)
			return nil
		},
		// RunRenameHooks runs the after-worktree-rename hooks in each of
		// the task's worktrees, renamed, with WISP_OLD_NAME, through
		// scripts.RunContext: under the run's deadline, in a process group
		// of their own with no terminal input (scripts.InBackground), even
		// in a foreground wisp _run finishing a rename cut short, so a
		// Ctrl-C past the pivot doesn't stop them and they never read the
		// terminal, as they never did. A hook that fails is a warning, as
		// it always was, and the others run.
		RunRenameHooks: func(ctx context.Context, taskID task.ID, oldName string) error {
			if err := policycheck.CheckWhy(ctx, policycheck.Rename, string(taskID)); err != nil {
				return err
			}
			members, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			number, err := ports.Number(st.DB, taskID.Qid())
			logErr("reading the task's number for its rename hooks", err)
			const event = "after-worktree-rename"
			for _, w := range members {
				env := setupEnv(cfg, w, number)
				env.OldName = oldName
				global, repo := scripts.Resolve(event, cfg.Hooks, cfg.RepoHooks(w.Repo))
				if err := scripts.RunContext(scripts.InBackground(ctx), event, global, repo, w.Path, env); err != nil {
					fmt.Fprintf(os.Stderr, "wisp: warning: %s: %v\n", w.Qualified(), err)
				}
			}
			return nil
		},
	}
}
