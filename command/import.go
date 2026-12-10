package command

import (
	"fmt"
	"os"
	"strings"

	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// RunImport imports the old JSON records into wisp.db. Every other
// command does this on its own the first time; this one previews it.
func RunImport(args []string) {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		default:
			fmt.Fprintln(os.Stderr, "usage: wisp import [--dry-run]")
			os.Exit(1)
		}
	}

	// sqlite.Open directly: openStore would import before we could preview.
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		fatal("%v", err)
	}
	defer st.Close()

	dir := task.LegacyDir()
	rep, err := task.Import(st, dir, worktree.IsWorktree, saveOldLayout(st), dryRun)
	if err != nil {
		fatal("%v", err)
	}
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	defer adoptWorktrees(st, dryRun)
	if len(rep.Imported)+len(rep.Skipped) == 0 {
		fmt.Printf("wisp: no JSON records in %s; nothing to import\n", dir)
		return
	}
	fmt.Printf("wisp: %s %d records from %s into %s\n", verb, len(rep.Imported), dir, st.Path)
	printNames("already in the database", rep.Skipped)
	printNames("worktree missing (flagged; wisp prune will offer to remove them)", rep.Missing)
	if rep.MovedTo != "" {
		fmt.Printf("wisp: the JSON records are kept in %s\n", rep.MovedTo)
	} else if dryRun {
		fmt.Printf("wisp: then %s would move to %s.bak\n", dir, strings.TrimRight(dir, "/"))
	}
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
func adoptWorktrees(st *sqlite.Store, dryRun bool) {
	cfg := loadConfig()
	if cfg.OldRoot == "" {
		return
	}
	rep, err := task.Adopt(st, cfg.OldRoot, worktree.IsLinked, repo.Of, saveOldLayout(st), dryRun)
	if err != nil {
		fatal("adopting worktrees: %v", err)
	}
	verb := "adopted"
	if dryRun {
		verb = "would adopt"
	}
	if len(rep.Adopted) > 0 {
		fmt.Printf("wisp: %s %d %s under %s with no record, as archived:\n", verb, len(rep.Adopted), plural(len(rep.Adopted), "worktree", "worktrees"), cfg.OldRoot)
		for _, n := range rep.Adopted {
			fmt.Printf("    %s\n", n)
		}
	}
	printNames("not adopted: the folder name can't be a task name", rep.BadName)
}

// saveOldLayout records a worktree from the old layout in one
// transaction: the worktree as its own task, and the task's session, named
// repo/name and stopped when the worktree is archived.
func saveOldLayout(st *sqlite.Store) func(*task.Worktree) error {
	return func(w *task.Worktree) error {
		tx, err := st.DB.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		if err := task.Create(tx, w); err != nil {
			return err
		}
		id, err := session.Create(tx, w.TaskID, w.Qualified())
		if err != nil {
			return err
		}
		if err := session.SetStopped(tx, id, w.Archived); err != nil {
			return err
		}
		return tx.Commit()
	}
}
