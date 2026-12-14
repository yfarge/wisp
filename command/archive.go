package command

import (
	"context"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/archive"
	"wisp/lib/wire"
)

// RunArchive is `wisp archive [<task>]`: it saves the session's snapshot
// and stops it, keeping the worktrees, the records, the databases and the
// number. The task is hidden from the default list; wisp resume brings it
// back, agents and all.
//
// It runs in wispd (POST /v1/tasks/archive): wispd checks and plans the
// archive as the caller (archive.Prepare), and starts its run, which
// locks the task; this command says wispd's lines, then watches the run
// to its end (runThroughWispd), Ctrl-C as Decision 29 says, and the line
// the run says once it completes: how to bring the task back. From inside
// the session it stops, it leaves the run to wispd once wispd's lines are
// said: the run's stop switches its terminal away first. Until the
// session stops, a failure or a cancel undoes it.
func RunArchive(args []string) error {
	in, err := archiveRequest(args)
	if err != nil {
		return err
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	_, err = runThroughWispd(ctx, c, wire.PathArchiveTask, in)
	return err
}

// archiveRequest is wisp archive args…'s request: the task ("" for the
// caller's own) and the caller's command (runCommand), its terminal's
// environment included. wisp prune's archives are built here too.
func archiveRequest(args []string) (wire.ArchiveTask, error) {
	if len(args) > 1 {
		return wire.ArchiveTask{}, errs.UsageText(archive.Usage)
	}
	in := wire.ArchiveTask{RunCommand: runCommand()}
	if len(args) == 1 {
		in.Ref = args[0]
	}
	return in, nil
}
