package compose

import (
	"context"
	"sync"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-orchestration/restore"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Host is what wisp's workflows take from wispd besides the store and the
// config: wisp's path (Exe), which their windows and agents' lines run,
// wispd's log, for bookkeeping that failed, Capturer, which saves the
// running sessions' snapshots, reading and registering panes as wispd's
// status chore does, Watch, which watches each agent a workflow resumed
// (Watcher), and Purge, which pokes wispd's purge chore after a remove.
type Host struct {
	Exe      string
	Logf     func(format string, args ...any)
	Capturer snapshot.Capturer
	Watch    agent.Watcher
	Purge    func()
}

// Watches are wispd's watches of the agents its workflows resumed, each
// in a goroutine of its own, until Stop: wispd stopping forgets them.
type Watches struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
	life    context.Context
	end     context.CancelFunc
}

// NewWatches gives the watches of a wispd whose life is ctx.
func NewWatches(ctx context.Context) *Watches {
	life, end := context.WithCancel(ctx)
	return &Watches{life: life, end: end}
}

// Watcher watches each agent a workflow resumed (agent.Watcher). One
// whose resume failed (claude.WatchResumed) is marked failed, and its
// pane starts fresh (agent.ResumeFailed), with the environment of the run
// that started it. What fails is logged. Once Stop has begun it starts
// none: a run's agents step may outlive wispd's release of its runs.
func (w *Watches) Watcher(st *sqlite.Store, exe string, logf func(format string, args ...any)) agent.Watcher {
	return func(ctx context.Context, s agent.ToStart) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.stopped {
			return
		}
		wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(w.life, cancel)
		w.wg.Go(func() {
			defer cancel()
			defer stop()
			if !claude.WatchResumed(wctx, s.TmuxPane) || wctx.Err() != nil {
				return
			}
			if err := agent.ResumeFailed(wctx, st, exe, tmux.SendLine, s); err != nil {
				logf("wispd: the agent in %s, whose resume failed: %v", s.TmuxPane, err)
			}
		})
	}
}

// Stop ends every watch, and waits for each to return; a watch asked for
// after starts nothing. wispd stops them before its store closes.
func (w *Watches) Stop() {
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
	w.end()
	w.wg.Wait()
}

// Workflows is the registry of the workflows wispd runs over st, under
// cfg, the config the request that starts a run loaded: wisp's own (add,
// remove, archive, rename, migrate and resume), then extra, a test
// build's.
func Workflows(st *sqlite.Store, cfg Config, h Host, extra ...run.Workflow) *run.Registry {
	own := []run.Workflow{
		add.Workflow(add.Deps{Store: st, Config: AddConfig(cfg), Exe: h.Exe, Logf: h.Logf, Watch: h.Watch}),
		remove.Workflow(remove.Deps{Store: st, Config: RemoveConfig(cfg), Exe: h.Exe, Logf: h.Logf, Capturer: h.Capturer, Watch: h.Watch, Purge: h.Purge}),
		archive.Workflow(archive.Deps{Store: st, Capturer: h.Capturer}),
		rename.Workflow(rename.Deps{Store: st, Config: RenameConfig(cfg), Logf: h.Logf}),
		migrate.Workflow(migrate.Deps{Store: st, Config: MigrateConfig(cfg), Exe: h.Exe, Logf: h.Logf, Capturer: h.Capturer, Watch: h.Watch}),
		resume.Workflow(resume.Deps{Store: st, Config: ResumeConfig(cfg), Exe: h.Exe, Logf: h.Logf, Watch: h.Watch}),
	}
	return run.NewRegistry(append(own, extra...)...)
}

// AddConfig is the sections of cfg add reads.
func AddConfig(cfg Config) add.Config {
	return add.Config{Task: cfg.Task, Worktree: cfg.Worktree, Repo: cfg.Repo, Setup: cfg.Setup, Session: cfg.Session, Agent: cfg.Agent}
}

// RemoveConfig is the sections of cfg remove reads.
func RemoveConfig(cfg Config) remove.Config {
	return remove.Config{Task: cfg.Task, Worktree: cfg.Worktree, Repo: cfg.Repo, Setup: cfg.Setup, Session: cfg.Session, Agent: cfg.Agent}
}

// ArchiveConfig is the sections of cfg archive reads.
func ArchiveConfig(cfg Config) archive.Config { return archive.Config{Task: cfg.Task} }

// RenameConfig is the sections of cfg rename reads.
func RenameConfig(cfg Config) rename.Config {
	return rename.Config{Task: cfg.Task, Repo: cfg.Repo, Setup: cfg.Setup}
}

// ResumeConfig is the sections of cfg resume reads.
func ResumeConfig(cfg Config) resume.Config {
	return resume.Config{Task: cfg.Task, Repo: cfg.Repo, Session: cfg.Session, Agent: cfg.Agent}
}

// RestoreConfig is the sections of cfg wisp resume --all's plan reads.
func RestoreConfig(cfg Config) restore.Config { return restore.Config{Task: cfg.Task} }

// MigrateConfig is the sections of cfg migrate reads.
func MigrateConfig(cfg Config) migrate.Config {
	return migrate.Config{Task: cfg.Task, Worktree: cfg.Worktree, Repo: cfg.Repo, Session: cfg.Session, Agent: cfg.Agent}
}
