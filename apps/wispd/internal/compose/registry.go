package compose

import (
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// Host is what wisp's workflows take from wispd besides the store and the
// config: wisp's path (Exe), which their windows and agents' lines run,
// and wispd's log, for bookkeeping that failed.
type Host struct {
	Exe  string
	Logf func(format string, args ...any)
}

// Workflows is the registry of the workflows wispd runs over st, under
// cfg, the config the request that starts a run loaded: wisp's own that
// have moved here (add), then extra, a test build's. The rest move here
// one by one, each with the task that moves its command to wispd; until
// then the CLI runs and finishes them, and wispd leaves their runs alone.
func Workflows(st *sqlite.Store, cfg Config, h Host, extra ...run.Workflow) *run.Registry {
	own := []run.Workflow{add.Workflow(add.Deps{Store: st, Config: AddConfig(cfg), Exe: h.Exe, Logf: h.Logf})}
	return run.NewRegistry(append(own, extra...)...)
}

// AddConfig is the sections of cfg add reads.
func AddConfig(cfg Config) add.Config {
	return add.Config{Task: cfg.Task, Worktree: cfg.Worktree, Repo: cfg.Repo, Setup: cfg.Setup, Session: cfg.Session, Agent: cfg.Agent}
}
