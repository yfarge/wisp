package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/wire"
)

// taskRoutes are the task commands wispd runs: POST /v1/tasks/add,
// /v1/tasks/remove, /v1/tasks/archive and /v1/tasks/rename, POST
// /v1/tasks/about and /v1/tasks/done, which run no workflow, wisp
// resume's: POST /v1/tasks/resume and GET /v1/restore, wisp prune's
// plan, GET /v1/prune, and wisp migrate's: GET /v1/migrate, and POST
// /v1/migrate/undo, /v1/migrate/run and /v1/migrate/trash.
func (d Deps) taskRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		http.MethodPost + " " + wire.PathAddTask:      d.addTask,
		http.MethodPost + " " + wire.PathRemoveTask:   d.removeTask,
		http.MethodPost + " " + wire.PathArchiveTask:  d.archiveTask,
		http.MethodPost + " " + wire.PathRenameTask:   d.renameTask,
		http.MethodPost + " " + wire.PathAboutTask:    d.aboutTask,
		http.MethodPost + " " + wire.PathDoneTask:     d.doneTask,
		http.MethodPost + " " + wire.PathResumeTask:   d.resumeTask,
		http.MethodGet + " " + wire.PathRestore:       d.restorePlan,
		http.MethodGet + " " + wire.PathPrune:         d.prunePlan,
		http.MethodGet + " " + wire.PathMigrate:       d.migratePlan,
		http.MethodPost + " " + wire.PathMigrateUndo:  d.migrateUndo,
		http.MethodPost + " " + wire.PathMigrateRun:   d.migrateRun,
		http.MethodPost + " " + wire.PathMigrateTrash: d.migrateTrash,
	}
}

// addTask is POST /v1/tasks/add, wisp add, started as every task command
// is (startTask), with add.Check before the config is read (with a name
// and no repos, the repo of the caller's folder, then the name), then
// add.Prepare's checks and plan, the lines it said, and the session to
// attach to once the run completes. An add with nothing to run is NoRun.
// An unfinished add of a new task of the same name is the task's holder,
// met as any is. Each add also pokes wispd's purge chore first, which
// finishes what a remove left in the trash.
func (d Deps) addTask(w http.ResponseWriter, r *http.Request) {
	var in wire.AddTask
	var req add.Request
	check := func(ctx context.Context, cwd string) error {
		var err error
		req, err = add.Check(ctx, add.Request{Name: in.Name, Base: in.Base, About: in.About,
			Brief: in.Brief, BriefGiven: in.BriefGiven, Repos: in.Repos, NoAttach: in.NoAttach}, cwd)
		return err
	}
	d.startTask(w, r, "add", &in, &in.RunCommand, check, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		acfg := compose.AddConfig(cfg)
		d.purge()
		p, err := add.Prepare(ctx, d.Store, acfg, req, cwd)
		return plan{Begin: p.Begin, Lines: linesOf(p.Lines), NoRun: p.NoRun, Attach: p.Attach}, err
	})
}

// purge pokes wispd's purge chore (Purge), which runs wisp _purge as
// wispd's child when a trash holds anything: it outlives the request,
// logs to purge.log, and one runs at a time.
func (d Deps) purge() {
	if d.Purge != nil {
		d.Purge()
	}
}

// logWarnings logs the config's warnings, for a request that says
// nothing of them.
func (d Deps) logWarnings(warnings []string) {
	for _, w := range warnings {
		if d.Logf != nil {
			d.Logf("%s", w)
		}
	}
}
