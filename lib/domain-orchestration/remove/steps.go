package remove

import (
	"context"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-agent/agent"
	agentconfig "wisp/lib/domain-agent/config"
	rebuild "wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	repoconfig "wisp/lib/domain-repo/config"
	sessionconfig "wisp/lib/domain-session/config"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	setupconfig "wisp/lib/domain-setup/config"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Config is what remove reads of config.toml: each domain's section it
// needs. wispd reads it for each request, and converts it from its own.
type Config struct {
	Task     taskconfig.Section
	Worktree worktreeconfig.Section
	Repo     repoconfig.Section
	Setup    setupconfig.Section
	Session  sessionconfig.Section
	Agent    agentconfig.Section
}

// Deps are what the remove's activities work with: the store, the config,
// wisp's path (Exe), which a rebuilt session's windows and agents' lines
// run and the purge starts, Logf, for bookkeeping that failed and doesn't
// fail the remove, and Capturer, which saves the running sessions'
// snapshots (snapshot.Capturer).
type Deps struct {
	Store    *sqlite.Store
	Config   Config
	Exe      string
	Logf     func(format string, args ...any)
	Capturer snapshot.Capturer
}

// rebuilder is resume's Deps for d.
func (d Deps) rebuilder() rebuild.Deps {
	return rebuild.Deps{Store: d.Store, Exe: d.Exe, Logf: d.Logf,
		Config: rebuild.Config{Repo: d.Config.Repo, Session: d.Config.Session, Agent: d.Config.Agent}}
}

// steps are what the remove's activities do outside its records and
// worktrees: the session's snapshot, bringing the session or a repo's
// windows back, and the purge. Each checks the policy first, as the
// caller ctx carries, and refuses with no caller. Tests stand in for
// them.
type steps struct {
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

// Workflow is remove, its activities working with d. Once a run that
// kept its task completes, its Completed links the task's skills again.
func Workflow(d Deps) run.Workflow {
	w := workflow(d.steps())
	w.Completed = completed
	return w
}

// steps are the remove's steps, done for real. Each finds the task's
// session by its id: a resumed run's environment holds the starter's
// TMUX_PANE, which no step may rely on.
func (d Deps) steps() steps {
	st := d.Store
	rb := d.rebuilder()
	return steps{
		// CaptureSnapshot saves the running sessions, as wisp archive
		// does, so the task's can be rebuilt as it was.
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error {
			if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			procs, err := snapshot.Procs()
			if err != nil && d.Logf != nil {
				d.Logf("reading the process table for %s's snapshot: %v", taskID.DisplayID(), err)
			}
			d.Capturer.Capture(st, procs)
			return nil
		},
		// ResumeSession rebuilds the task's stopped session from its
		// snapshot and starts its agents, as wisp resume does, even when
		// the rebuild failed partway. A session running by now is left as
		// it is.
		ResumeSession: func(ctx context.Context, taskID task.ID) error {
			if err := check.Check(ctx, "task", "resume", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			if session.Tagged(taskID.Qid()) != "" {
				return nil
			}
			ms, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			if len(ms) == 0 {
				return errs.New(errs.Internal, "task %s has no worktrees to bring its session back for", taskID.DisplayID())
			}
			snap, _ := snapshot.Get(st, taskID.Qid())
			starts, err := rebuild.Rebuild(ctx, rb, ms, snap, rb.Records([]string{string(taskID)}))
			agent.Starts(ctx, starts, d.Exe, tmux.SendLine)
			return err
		},
		// OpenRepoWindows opens a repo's windows in the task's session, the
		// one tagged with its id: only those it hasn't got yet
		// (session.Unopened), as it may be tried again.
		OpenRepoWindows: func(ctx context.Context, taskID task.ID, repo string) error {
			if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			name := session.Tagged(taskID.Qid())
			if name == "" {
				return nil // the session stopped meanwhile: no windows to open
			}
			ms, err := task.Members(st, taskID)
			if err != nil {
				return err
			}
			for _, w := range ms {
				if w.RepoName == repo {
					hasSetup := len(d.Config.Repo.SetupFor(w.Repo)) > 0
					return rb.Open(ctx, name, session.Unopened(name, rb.RepoLayoutOf(w, hasSetup)), session.Tags{})
				}
			}
			return errs.New(errs.Internal, "task %s has no %s worktree to open windows for", taskID.DisplayID(), repo)
		},
		// Purge starts wisp _purge, detached and at background priority
		// (trash.PurgeCommand), as the run's caller would start it: with
		// the run's environment, and taskpolicy found on its PATH. Any
		// caller may: the purge activity has checked the worktrees.
		Purge: func(ctx context.Context) error {
			if _, ok := actor.From(ctx); !ok {
				return check.ErrNoCaller
			}
			lookPath := func(file string) (string, error) { return stdio.LookPath(ctx, file) }
			return process.SpawnDetached(ctx, trash.PurgeCommand(d.Exe, lookPath))
		},
	}
}
