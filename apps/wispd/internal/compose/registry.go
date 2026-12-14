package compose

import (
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-orchestration/rename"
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
// cfg, the config the request that starts a run loaded: wisp's own (add,
// remove, archive, rename and migrate), then extra, a test build's.
func Workflows(st *sqlite.Store, cfg Config, h Host, extra ...run.Workflow) *run.Registry {
	own := []run.Workflow{
		add.Workflow(add.Deps{Store: st, Config: AddConfig(cfg), Exe: h.Exe, Logf: h.Logf}),
		remove.Workflow(remove.Deps{Store: st, Config: RemoveConfig(cfg), Exe: h.Exe, Logf: h.Logf, Capturer: h.Capturer}),
		archive.Workflow(archive.Deps{Store: st, Capturer: h.Capturer}),
		rename.Workflow(rename.Deps{Store: st, Config: RenameConfig(cfg), Logf: h.Logf}),
		migrate.Workflow(migrate.Deps{Store: st, Config: MigrateConfig(cfg), Exe: h.Exe, Logf: h.Logf, Capturer: h.Capturer}),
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

// MigrateConfig is the sections of cfg migrate reads.
func MigrateConfig(cfg Config) migrate.Config {
	return migrate.Config{Task: cfg.Task, Worktree: cfg.Worktree, Repo: cfg.Repo, Session: cfg.Session, Agent: cfg.Agent}
}
