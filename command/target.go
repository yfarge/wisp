package command

import (
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// isRepoName reports whether a recorded worktree is of a repo by this name.
func isRepoName(st *sqlite.Store, name string) (bool, error) {
	return worktree.InRepo(st.DB, name)
}
