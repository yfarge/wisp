package command

import (
	"context"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/remove"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// removeSteps fills the remove workflow's Steps: what stays in wisp's
// command until the daemon (Decision 16), because it shares code with
// wisp archive, wisp resume and wisp add. Each checks the policy first, as
// the run's caller ctx carries, and finds the task's session by its id: a
// resumed run's environment holds the starter's TMUX_PANE, which no step
// may rely on.
func removeSteps(st *sqlite.Store, cfg *config.Config) remove.Steps {
	return remove.Steps{
		// CaptureSnapshot saves the running sessions, as wisp archive does,
		// so the task's can be rebuilt as it was.
		CaptureSnapshot: captureSnapshot(st),
		// ResumeSession rebuilds the task's stopped session from its
		// snapshot and starts its agents, as wisp resume does. A session
		// running by now is left as it is.
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := policycheck.Check(ctx, "task", "resume", policycheck.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			if session.Tagged(taskID.Qid()) != "" {
				return nil
			}
			members, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			if len(members) == 0 {
				return errs.New(errs.Internal, "task %s has no worktrees to bring its session back for", taskID.DisplayID())
			}
			snap, _ := snapshot.Get(st, taskID.Qid())
			starts, err := buildSession(st, cfg, members, snap, loadRecords(st, []string{string(taskID)}))
			// Started even when building failed partway, as wisp resume does.
			startAgents(starts, &summary{}, runIn)
			return err
		},
		// OpenRepoWindows opens a repo's windows in the task's session, the
		// one tagged with its id: only those it hasn't got yet (unopened),
		// as it may be tried again.
		OpenRepoWindows: func(ctx context.Context, taskID task.ID, repo string) error {
			if err := policycheck.Check(ctx, "task", "add-repo", policycheck.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			name := session.Tagged(taskID.Qid())
			if name == "" {
				return nil // the session stopped meanwhile: no windows to open
			}
			members, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			for _, w := range members {
				if w.RepoName != repo {
					continue
				}
				hasSetup := len(cfg.SetupFor(w.Repo)) > 0
				if err := openWindows(name, taskID, nil, unopened(name, repoWindows(cfg, w, process.Self(), hasSetup))); err != nil {
					return err
				}
				tagPanes(st, name)
				return nil
			}
			return errs.New(errs.Internal, "task %s has no %s worktree to open windows for", taskID.DisplayID(), repo)
		},
		// Purge starts wisp _purge, detached, which empties the trash. Any
		// caller may: the purge activity has checked the worktrees.
		Purge: func(ctx context.Context) error {
			if _, ok := actor.From(ctx); !ok {
				return policycheck.ErrNoCaller
			}
			// It starts as the run's caller would start it: with the run's
			// environment, and taskpolicy found on its PATH.
			lookPath := func(file string) (string, error) { return stdio.LookPath(ctx, file) }
			return process.SpawnDetached(ctx, purgeCommand(process.Self(), lookPath))
		},
	}
}
