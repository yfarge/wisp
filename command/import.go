package command

import (
	"context"
	"fmt"
	"strings"

	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

const importUsage = "usage: wisp import [--dry-run]"

// RunImport imports the old JSON records into wisp.db. Every other
// command does this on its own the first time; this one previews it.
func RunImport(args []string) (err error) {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		default:
			return errs.UsageText(importUsage)
		}
	}
	if err := refuseAgent(caller(), "database", "import", policycheck.Facts{}); err != nil {
		return err
	}

	// Not openStore: it would import before we could preview.
	r, err := defaultReach()
	if err != nil {
		return errs.New(errs.Internal, "%w", err)
	}
	st, err := r.currentStore(context.Background())
	if err != nil {
		return err
	}
	defer st.Close()

	dir := task.LegacyDir()
	rep, err := task.Import(st, dir, worktree.IsWorktree, saveOldLayout(st), dryRun)
	if err != nil {
		return err
	}
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	// Run at return, so adoption prints after the import's lines. Its
	// failure is the result only when nothing failed before.
	defer func() {
		if aerr := adoptWorktrees(st, dryRun); aerr != nil && err == nil {
			err = aerr
		}
	}()
	if len(rep.Imported)+len(rep.Skipped) == 0 {
		fmt.Printf("wisp: no JSON records in %s; nothing to import\n", dir)
		return nil
	}
	fmt.Printf("wisp: %s %d records from %s into %s\n", verb, len(rep.Imported), dir, st.Path)
	printNames("already in the database", rep.Skipped)
	printNames("worktree missing (flagged; wisp prune will offer to remove them)", rep.Missing)
	if rep.MovedTo != "" {
		fmt.Printf("wisp: the JSON records are kept in %s\n", rep.MovedTo)
	} else if dryRun {
		fmt.Printf("wisp: then %s would move to %s.bak\n", dir, strings.TrimRight(dir, "/"))
	}
	return nil
}

func printNames(label string, names []string) {
	if len(names) == 0 {
		return
	}
	fmt.Printf("  %s (%d):\n", label, len(names))
	for _, n := range names {
		fmt.Printf("    %s\n", n)
	}
}

// adoptWorktrees records the worktrees under worktree_dir (the old root) that have no
// record, as archived.
func adoptWorktrees(st *sqlite.Store, dryRun bool) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Worktree.OldRoot == "" {
		return nil
	}
	rep, err := task.Adopt(st, cfg.Worktree.OldRoot, worktree.IsLinked, func(p string) string { return repo.Of(context.Background(), p) }, saveOldLayout(st), dryRun)
	if err != nil {
		return errs.New(errs.Internal, "adopting worktrees: %w", err)
	}
	verb := "adopted"
	if dryRun {
		verb = "would adopt"
	}
	if len(rep.Adopted) > 0 {
		fmt.Printf("wisp: %s %d %s under %s with no record, as archived:\n", verb, len(rep.Adopted), plural(len(rep.Adopted), "worktree", "worktrees"), cfg.Worktree.OldRoot)
		for _, n := range rep.Adopted {
			fmt.Printf("    %s\n", n)
		}
	}
	printNames("not adopted: the folder name can't be a task name", rep.BadName)
	return nil
}

// saveOldLayout records a worktree from the old layout in one
// transaction: its own task, named repo/name with the worktree as its
// folder (task), the worktree (worktree), its member row (taskmembers),
// and the task's session, named repo/name and stopped when the worktree is
// archived (session). It fills in w.ID, TaskID, TaskName and Folder.
func saveOldLayout(st *sqlite.Store) func(*task.Worktree) error {
	return func(w *task.Worktree) error {
		tx, err := st.DB.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		// Before the task, whose name repo/name would clash first.
		if taken, err := worktree.Recorded(tx, w.Repo, w.Name); err != nil {
			return err
		} else if taken {
			return fmt.Errorf("worktree '%s' already exists", w.Qualified())
		}
		taskID, err := task.Create(tx, w.Qualified(), w.Path, w.CreatedAt)
		if err != nil {
			return err
		}
		row := w.WorktreeRow()
		if err := worktree.Insert(tx, &row); err != nil {
			return err
		}
		if err := taskmembers.Add(tx, taskID, row.ID); err != nil {
			return err
		}
		id, err := session.Create(tx, taskID.Qid(), w.Qualified())
		if err != nil {
			return err
		}
		if err := session.SetStopped(tx, id, w.Archived); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		w.ID, w.TaskID, w.TaskName, w.Folder = row.ID, taskID, w.Qualified(), w.Path
		return nil
	}
}
