package compose

import (
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// Workflows is the registry of the workflows wispd runs over st, under
// cfg, the config the request that starts a run loaded: extra, a test
// build's. wisp's own move here one by one, each with the task that moves
// its command to wispd; until then the CLI runs and finishes them, and
// wispd leaves their runs alone.
func Workflows(st *sqlite.Store, cfg Config, extra ...run.Workflow) *run.Registry {
	_, _ = st, cfg // wisp's own workflows read both
	return run.NewRegistry(extra...)
}
