package command

import (
	"context"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-task/task"
	"wisp/lib/wire"
)

// RunRename is `wisp rename <task> <new> [--branch]`: it moves a task's
// folder and renames its records and session, and with --branch its
// branch too. Every collision is checked before anything changes. The
// session must be stopped: its agents and servers hold the old paths. The
// after-worktree-rename hook gets WISP_OLD_NAME, to rename what's named
// after the task, such as its database.
//
// It runs in wispd (POST /v1/tasks/rename): wispd checks and plans the
// rename as the caller (rename.Prepare), and starts its run, which locks
// the task; this command says wispd's lines, then watches the run to its
// end (runThroughWispd), Ctrl-C as Decision 29 says, and the line the run
// says once it completes: how to bring the task back. Until the records
// are renamed, a failure or a cancel undoes it: the folder goes back, and
// git is told.
func RunRename(args []string) error {
	args, branch := takeFlag(args, "--branch")
	if len(args) != 2 {
		return errs.UsageText(rename.Usage)
	}
	if err := task.ValidateName(args[1]); err != nil {
		return err
	}
	in := wire.RenameTask{RunCommand: runCommand(), TaskRef: wire.TaskRef{Ref: args[0]}, To: args[1], Branch: branch}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	_, err = runThroughWispd(ctx, c, wire.PathRenameTask, in)
	return err
}
