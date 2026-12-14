package task

import (
	"context"
	"path/filepath"

	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// MainCheckoutOf finds the main checkout of w's repo when w's folder is
// gone, or git has lost track of it: the folder a repo with no origin is
// keyed by, the repo cwd is in when it is w's, or the repo of another of
// its worktrees whose folder is there. "" when none is.
func MainCheckoutOf(ctx context.Context, st *sqlite.Store, w *Worktree, cwd string) string {
	if w.Repo == "" {
		return "" // a record from before repos with no origin were keyed by folder
	}
	if filepath.IsAbs(w.Repo) && worktree.IsMainCheckout(w.Repo) {
		return w.Repo
	}
	if dir := repo.MainCheckout(ctx, cwd); dir != "" && repo.Of(ctx, dir) == w.Repo {
		return dir
	}
	all, _ := List(st)
	for _, o := range all {
		if o.ID != w.ID && o.Repo == w.Repo && worktree.IsWorktree(o.Path) {
			if dir := repo.MainCheckout(ctx, o.Path); dir != "" {
				return dir
			}
		}
	}
	return ""
}
