package compose

import (
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
)

// Host is what wisp's workflows take from wispd besides the store and the
// config: wisp's path (Exe), which their windows and agents' lines run,
// wispd's log, for bookkeeping that failed, and Capturer, which saves the
// running sessions' snapshots, reading and registering panes as wispd's
// status chore does.
type Host struct {
	Exe      string
	Logf     func(format string, args ...any)
	Capturer snapshot.Capturer
}

// Workflows is the registry of the workflows wispd runs over st, under
// cfg, the config the request that starts a run loaded: wisp's own that
// have moved here (add, remove), then extra, a test build's. The rest
// move here one by one, each with the task that moves its command to
// wispd; until then the CLI runs and finishes them, and wispd leaves their
// runs alone.
func Workflows(st *sqlite.Store, cfg Config, h Host, extra ...run.Workflow) *run.Registry {
	own := []run.Workflow{
		add.Workflow(add.Deps{Store: st, Config: AddConfig(cfg), Exe: h.Exe, Logf: h.Logf}),
		remove.Workflow(remove.Deps{Store: st, Config: RemoveConfig(cfg), Exe: h.Exe, Logf: h.Logf, Capturer: h.Capturer}),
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
