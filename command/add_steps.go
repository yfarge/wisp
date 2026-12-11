package command

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/add"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
	taskmembers "wisp/lib/domain-task/members"
	taskskills "wisp/lib/domain-task/skills"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// addSteps fills the add workflow's Steps: what stays in wisp's command
// until the daemon (Decision 16), because it reads the config or shares
// code with wisp resume and wisp setup. Each checks the policy first, as
// the run's caller ctx carries (Decision 15's second table), and names
// its tmux session or panes: a resumed run's environment holds the
// starter's TMUX_PANE, which no step may rely on.
func addSteps(st *sqlite.Store, cfg *config.Config) add.Steps {
	return add.Steps{
		// Settings writes the task's Claude settings, then links its repos'
		// skills, as the task's repos just changed.
		Settings: func(ctx context.Context, taskID task.ID, folder string) error {
			if err := policycheck.Check(ctx, "task", "add-repo", policycheck.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			writeTaskSettings(cfg, folder)
			members, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			linkTaskSkills(folder, members, true)
			return nil
		},
		// OpenSession lays out a new task's session: its agent windows and
		// each repo's, the first agent on the brief, tagged with the task.
		// A session of the task's name that wisp didn't make gets the repos'
		// windows alone, as before.
		OpenSession: func(ctx context.Context, in add.Input, setupRuns map[string]int64) error {
			if err := policycheck.Check(ctx, "task", "add-repo", policycheck.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			added, err := addedWorktrees(st, in)
			if err != nil {
				return err
			}
			hasRun := func(w *task.Worktree) bool { return setupRuns[w.RepoName] != 0 }
			if tmux.SessionExists(in.Name) {
				for _, w := range added {
					if err := openWindows(in.Name, in.TaskID, nil, repoWindows(cfg, w, process.Self(), hasRun(w))); err != nil {
						return err
					}
				}
				tagPanes(st, in.Name)
				return nil
			}
			specs := taskWindows(cfg, added, process.Self(), hasRun)
			if in.Brief != "" && !withBrief(specs, cfg.Restore.Allow, filepath.Join(in.Folder, "BRIEF.md")) {
				fmt.Println("wisp: no agent window in the config to start on the brief; BRIEF.md is in the task folder")
			}
			number, err := taskNumber(st, in.TaskID, in.Name)
			if err != nil {
				return err
			}
			if err := openWindows(in.Name, in.TaskID, sessionEnv(number), specs); err != nil {
				return err
			}
			if err := setSessionTag(in.Name, in.TaskID); err != nil {
				return err
			}
			tagPanes(st, in.Name)
			return nil
		},
		// OpenRepoWindows opens a repo's windows in the task's session,
		// unless it stopped meanwhile (stoppedMeanwhile).
		OpenRepoWindows: func(ctx context.Context, in add.Input, repo string, setupRun int64) error {
			if err := policycheck.Check(ctx, "task", "add-repo", policycheck.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			if stopped, err := stoppedMeanwhile(ctx, st, cfg, in); err != nil || stopped {
				return err
			}
			w, err := addedWorktree(st, in, repo)
			if err != nil {
				return err
			}
			if err := openWindows(in.Name, in.TaskID, nil, repoWindows(cfg, w, process.Self(), setupRun != 0)); err != nil {
				return err
			}
			tagPanes(st, in.Name)
			return nil
		},
		// ResumeSession brings your stopped task back as it was before
		// this add, as wisp resume does: it unarchives the task and records
		// task_resumed, with the run, in one transaction, then rebuilds the
		// session from the task's other worktrees and starts its agents. A
		// session running by now (another add's, finished first) is left
		// as it is. The add it runs for is the run ctx names.
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := policycheck.Check(ctx, "task", "resume", policycheck.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			in, err := addInput(ctx, st)
			if err != nil {
				return err
			}
			return resumeOld(ctx, st, cfg, in)
		},
		// OpenSetupWindow opens a repo's setup window, running setupRun;
		// for an agent whose task stopped meanwhile, none.
		OpenSetupWindow: func(ctx context.Context, in add.Input, repo string, setupRun int64) error {
			if err := policycheck.Check(ctx, "task", "setup", policycheck.Facts{Task: string(in.TaskID)}); err != nil {
				return err
			}
			if in.Agent && !in.New && !tmux.SessionExists(in.Name) {
				return nil // stopped meanwhile: the user's resume sets it up
			}
			w, err := addedWorktree(st, in, repo)
			if err != nil {
				return err
			}
			return openSetupWindow(w, setupRun)
		},
	}
}

// resumeOld brings the task in's add joins back as it was before the add,
// as wisp resume does, unless its session runs by now: it unarchives the
// task and records task_resumed, with ctx's run, in one transaction, then
// rebuilds the session from the worktrees the task had before (Existing)
// and starts their agents.
func resumeOld(ctx context.Context, st *sqlite.Store, cfg *config.Config, in add.Input) error {
	if tmux.SessionExists(in.Name) {
		return nil
	}
	if err := unarchiveResumed(ctx, st, in.TaskID, in.Name); err != nil {
		return err
	}
	members, err := task.Members(st, in.TaskID)
	if err != nil {
		return err
	}
	var old []*task.Worktree
	for _, m := range members {
		if slices.Contains(in.Existing, m.ID) {
			old = append(old, m)
		}
	}
	if len(old) == 0 {
		return errs.New(errs.Internal, "%s has none of the worktrees it had before this add", in.Name)
	}
	snap, _ := snapshot.Get(st, in.TaskID.Qid())
	starts, err := buildSession(st, cfg, old, snap, loadRecords(st, []string{string(in.TaskID)}))
	if err != nil {
		return err
	}
	startAgents(st, starts, &summary{})
	return nil
}

// stoppedMeanwhile is what an add to a running task does when its session
// stopped while it ran, as when the user archives the task, before its
// windows open. An agent's add doesn't bring it back: the new worktrees
// are kept, archived when the task's others are, as keep_stopped does,
// and stoppedMeanwhile reports true (no windows to open). Your add brings
// the task back as it was (resumeOld), as the resume step does, and the
// windows open in it.
func stoppedMeanwhile(ctx context.Context, st *sqlite.Store, cfg *config.Config, in add.Input) (bool, error) {
	if in.New || tmux.SessionExists(in.Name) {
		return false, nil
	}
	if !in.Agent {
		if err := policycheck.Check(ctx, "task", "resume", policycheck.Facts{Task: string(in.TaskID)}); err != nil {
			return false, err
		}
		return false, resumeOld(ctx, st, cfg, in)
	}
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	rows, err := worktree.ForIDs(tx, in.Existing)
	if err != nil {
		return false, err
	}
	var had []worktree.Worktree
	for _, w := range rows {
		had = append(had, w)
	}
	if task.Archived(had) {
		var added []worktree.ID
		for _, rp := range in.Repos {
			added = append(added, rp.WorktreeID)
		}
		if err := task.SetAddedArchivedIn(ctx, tx, in.TaskID, added, true); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// addedWorktrees are the worktrees in's add made, as recorded, in its
// repos' order.
func addedWorktrees(st *sqlite.Store, in add.Input) ([]*task.Worktree, error) {
	members, err := task.Members(st, in.TaskID)
	if err != nil {
		return nil, err
	}
	byID := map[worktree.ID]*task.Worktree{}
	for _, m := range members {
		byID[m.ID] = m
	}
	var out []*task.Worktree
	for _, r := range in.Repos {
		w, ok := byID[r.WorktreeID]
		if !ok {
			return nil, errs.New(errs.Internal, "the add of %s has no record of its %s worktree", in.Name, r.RepoName)
		}
		out = append(out, w)
	}
	return out, nil
}

// addedWorktree is the worktree of repo in's add made.
func addedWorktree(st *sqlite.Store, in add.Input, repo string) (*task.Worktree, error) {
	added, err := addedWorktrees(st, in)
	if err != nil {
		return nil, err
	}
	for _, w := range added {
		if w.RepoName == repo {
			return w, nil
		}
	}
	return nil, errs.New(errs.Internal, "the add of %s has no repo %s", in.Name, repo)
}

// addInput is the input of the add run ctx names.
func addInput(ctx context.Context, st *sqlite.Store) (add.Input, error) {
	var in add.Input
	id := eventlog.RunOf(ctx)
	if id == "" {
		return in, errs.New(errs.Internal, "no add run to resume the session for")
	}
	r, err := run.Get(st.DB, run.ID(id))
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(r.Input, &in); err != nil {
		return in, errs.New(errs.Internal, "reading the add's input: %w", err)
	}
	return in, nil
}

// unarchiveResumed brings back every worktree of the task taskID and
// records task_resumed, as ctx's caller and run, in one transaction.
func unarchiveResumed(ctx context.Context, st *sqlite.Store, taskID task.ID, name string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ids, err := taskmembers.WorktreesOf(tx, taskID)
	if err != nil {
		return err
	}
	if err := worktree.SetArchived(tx, ids, false); err != nil {
		return err
	}
	if err := eventlog.RecordIn(ctx, tx, eventlog.Event{Kind: eventlog.TaskResumed, Task: name, TaskID: taskID.Qid()}); err != nil {
		return err
	}
	return tx.Commit()
}

// relinkSkills links a completed add's task's skills again. Its settings
// step links them, but a resumed run skips that step when the task's
// settings file is there, as it is for a task joined. So once an add
// completes, wherever it ran, the links are made again: after a run that
// linked them this changes nothing and says nothing; else it says what
// linkTaskSkills says when the links change.
func relinkSkills(st *sqlite.Store, r run.Run) {
	var in add.Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		logErr("reading the add's input to link its task's skills", err)
		return
	}
	members, err := task.Members(st, in.TaskID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking %s's skills: %v\n", in.Name, err)
		return
	}
	repos := skillRepos(members)
	if in.Folder == "" || len(repos) == 0 {
		return
	}
	res := taskskills.Reconcile(in.Folder, repos)
	if res.Changed == 0 {
		return
	}
	for _, line := range slices.Concat(res.Skipped, res.Errors) {
		fmt.Fprintf(os.Stderr, "wisp: %s\n", line)
	}
}
