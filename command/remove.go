package command

import (
	"context"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/wire"
)

// RunRemove is `wisp remove <task>[/<repo>] [--force] [--delete-branch]`:
// <task> removes the whole task, <task>/<repo> one repo's worktree (the
// last one takes the task with it). For each worktree it runs teardown,
// stops the session, or the repo's windows, moves the worktree into the
// trash, and deletes its records, which frees the number; once the task
// goes, the processes running in its folder that listen in its port block
// stop, and its folder goes. The branch stays unless --delete-branch, and
// only if it's merged into the base branch (as the remote has it), its
// upstream or the remote's default branch. --task, which removing a whole
// task once needed, is taken and ignored.
//
// It runs in wispd (POST /v1/tasks/remove): wispd checks and plans the
// remove as the caller (remove.Prepare), and starts its run, which locks
// the task; this command says wispd's lines, then watches the run to its
// end (runThroughWispd), Ctrl-C as Decision 29 says. A remove that closes
// the window this runs in leaves the run to wispd once wispd's lines are
// said, or it would die with its window. Until the first worktree is in
// the trash, a failure or a cancel undoes it; after, it is finished.
func RunRemove(args []string) error {
	in, err := removeRequest(args)
	if err != nil {
		return err
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	_, err = runThroughWispd(ctx, c, wire.PathRemoveTask, in)
	return err
}

// removeRequest is wisp remove args…'s request: the task or worktree,
// its flags and the caller's command (runCommand), its terminal's
// environment included. wisp prune's removes are built here too.
func removeRequest(args []string) (wire.RemoveTask, error) {
	in := wire.RemoveTask{RunCommand: runCommand()}
	args, in.Force = takeFlag(args, "--force")
	// The picker's: you confirmed the unpushed commits, which stay on the
	// branch. Uncommitted changes are still checked for, at removal.
	args, in.AllowUnpushed = takeFlag(args, "--allow-unpushed")
	args, in.DeleteBranch = takeFlag(args, "--delete-branch")
	args, _ = takeFlag(args, "--task")
	if len(args) != 1 {
		return wire.RemoveTask{}, errs.UsageText(remove.Usage)
	}
	in.Ref = args[0]
	return in, nil
}

// gitUnsaved counts a worktree's uncommitted changes and its commits that
// no remote has (worktree.UnsavedIn). err says git couldn't tell, which is
// no reason to think nothing would be lost.
func gitUnsaved(path string) (dirty, unpushed int, err error) {
	u, err := worktree.UnsavedIn(context.Background(), path)
	return u.Dirty, u.Unpushed, err
}

// onBranch reports whether a worktree's HEAD is on a branch, not detached.
func onBranch(path string) bool {
	return git.OnBranch(context.Background(), path)
}
