package worktree

import (
	"context"
	"fmt"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/git"
)

// RefuseUnsaved is remove's guard for the worktree at path, which remove
// names name: work that only the worktree holds isn't thrown away, and
// neither is a worktree git couldn't check. Both are conflicts that say
// --force removes it anyway; the caller doesn't call it when forced. A
// path that holds no checkout has nothing to lose.
//
// allowUnpushed lets commits no remote has through, as the picker does
// once you confirmed them: a branch keeps them. On a detached HEAD no
// branch does, so they are still refused. Uncommitted changes always are.
func RefuseUnsaved(ctx context.Context, path, name string, allowUnpushed bool) error {
	if !IsWorktree(path) {
		return nil
	}
	u, err := git.UnsavedIn(ctx, path)
	if err != nil {
		return errs.New(errs.Conflict, "couldn't check %s for unsaved work (%v); pass --force to remove it anyway", name, err)
	}
	if allowUnpushed && u.Unpushed > 0 {
		if !git.OnBranch(ctx, path) {
			return errs.New(errs.Conflict, "%s has %d %s on a detached HEAD, which no branch keeps; check out a branch, or pass --force", name, u.Unpushed, plural(u.Unpushed, "commit", "commits"))
		}
		u.Unpushed = 0
	}
	if u.Dirty == 0 && u.Unpushed == 0 {
		return nil
	}
	var what []string
	if u.Dirty > 0 {
		what = append(what, fmt.Sprintf("%d uncommitted %s", u.Dirty, plural(u.Dirty, "change", "changes")))
	}
	if u.Unpushed > 0 {
		what = append(what, fmt.Sprintf("%d %s on no remote", u.Unpushed, plural(u.Unpushed, "commit", "commits")))
	}
	return errs.New(errs.Conflict, "%s has %s; push or commit them, archive it (wisp archive), or pass --force", name, strings.Join(what, " and "))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
