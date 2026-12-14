package compose

import (
	"context"
	"errors"
	"fmt"
	"os"

	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// ImportLegacy imports the old JSON records in dir (task.LegacyDir) into
// st as wispd starts, then moves dir aside, as the first command did
// before wispd opened the store alone (7b-5 F25). Once it moved them, it
// adopts the worktrees under oldRoot (worktree_dir) that have no record,
// as archived. What it did, and what failed, goes to logf: a failure
// leaves the rest for the next start, and wispd serves anyway. With dir
// "" or no folder there, it does nothing.
func ImportLegacy(ctx context.Context, st *sqlite.Store, dir, oldRoot string, logf func(string, ...any)) {
	if dir == "" {
		return
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logf("importing old records from %s: %v", dir, err)
		}
		return
	}
	rep, err := task.Import(st, dir, worktree.IsWorktree, migrate.SaveOldLayout(st), false)
	if err != nil {
		logf("importing old records from %s: %v", dir, err)
		return
	}
	if rep.MovedTo == "" {
		return
	}
	missing := ""
	if len(rep.Missing) > 0 {
		missing = fmt.Sprintf(" (%d whose worktree is missing)", len(rep.Missing))
	}
	logf("imported %d old records into %s%s; the JSON records are kept in %s", len(rep.Imported), st.Path, missing, rep.MovedTo)
	if oldRoot == "" {
		return
	}
	adopted, err := task.Adopt(st, oldRoot, worktree.IsLinked, func(p string) string { return repo.Of(ctx, p) }, migrate.SaveOldLayout(st), false)
	switch {
	case err != nil:
		logf("adopting worktrees: %v", err)
	case len(adopted.Adopted) == 1:
		logf("adopted 1 worktree with no record, as archived (wisp list --all shows them, wisp prune cleans up)")
	case len(adopted.Adopted) > 1:
		logf("adopted %d worktrees with no record, as archived (wisp list --all shows them, wisp prune cleans up)", len(adopted.Adopted))
	}
}
