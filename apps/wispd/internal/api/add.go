package api

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/gateway/process"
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

// addTask is POST /v1/tasks/add, wisp add, started as every task
// command is (startTask), with add.Prepare's checks and plan, the lines it
// said, and the session to attach to once the run completes. An add with
// nothing to run is NoRun. An unfinished add of a new task of the same
// name is the task's holder, met as any is. Each add also starts wisp
// _purge first, finishing what a remove left in the trash (startPurge).
func (d Deps) addTask(w http.ResponseWriter, r *http.Request) {
	var in wire.AddTask
	d.startTask(w, r, "add", &in, &in.RunCommand, func(ctx context.Context, cfg compose.Config, cwd string) (plan, error) {
		acfg := compose.AddConfig(cfg)
		d.startPurge(ctx, trash.Dirs(acfg.Task.TasksDir, acfg.Worktree.OldRoot))
		p, err := add.Prepare(ctx, d.Store, acfg, add.Request{Name: in.Name, Base: in.Base, About: in.About,
			Brief: in.Brief, BriefGiven: in.BriefGiven, Repos: in.Repos, NoAttach: in.NoAttach}, cwd)
		return plan{Begin: p.Begin, Lines: linesOf(p.Lines), NoRun: p.NoRun, Attach: p.Attach}, err
	})
}

// startPurge starts wisp _purge, detached and at background priority
// (trash.PurgeCommand), with ctx's environment, the caller's, when a trash
// holds anything (trash.StartPurge), as the CLI did: it outlives the
// request and logs to purge.log, and another purge running finishes the
// job. A purge that can't start is logged; the next add tries again.
func (d Deps) startPurge(ctx context.Context, dirs []string) {
	bg := stdio.WithEnv(context.Background(), stdio.Env(ctx))
	err := trash.StartPurge(dirs, func() error {
		lookPath := func(file string) (string, error) { return stdio.LookPath(bg, file) }
		return process.SpawnDetached(bg, trash.PurgeCommand(process.Self(), lookPath))
	})
	if err != nil && d.Logf != nil {
		d.Logf("wispd: starting the purge: %v", err)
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
