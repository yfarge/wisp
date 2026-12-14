package worktree

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/git"
)

// Unsaved is the work only a worktree holds: its uncommitted changes, and
// its commits that no remote has.
type Unsaved struct{ Dirty, Unpushed int }

// UnsavedIn counts the worktree at path's unsaved work. err says git
// couldn't tell, which is no reason to think nothing would be lost.
func UnsavedIn(ctx context.Context, path string) (Unsaved, error) {
	out, err := git.StatusPorcelain(ctx, path)
	if err != nil {
		return Unsaved{}, fmt.Errorf("git status: %v", gitErr(err))
	}
	dirty := countLines(string(out))
	out, err = git.UnpushedCount(ctx, path)
	if err != nil {
		return Unsaved{}, fmt.Errorf("git rev-list: %v", gitErr(err))
	}
	unpushed, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return Unsaved{}, fmt.Errorf("git rev-list: %v", err)
	}
	return Unsaved{Dirty: dirty, Unpushed: unpushed}, nil
}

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
	u, err := UnsavedIn(ctx, path)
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

// gitErr is git's own message when it gave one: the last line it wrote.
func gitErr(err error) string {
	lines := strings.Split(strings.TrimSpace(git.Stderr(err)), "\n")
	if msg := lines[len(lines)-1]; msg != "" {
		return msg
	}
	return err.Error()
}

func countLines(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
