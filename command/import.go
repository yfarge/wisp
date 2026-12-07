package command

import (
	"fmt"
	"os"
	"strings"

	"ws/store"
	"ws/workspace"
	"ws/worktree"
)

// RunImport imports the old JSON workspace records into ws.db. Every other
// command does this on its own the first time; this one previews it.
func RunImport(args []string) {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run", "-n":
			dryRun = true
		default:
			fmt.Fprintln(os.Stderr, "usage: ws import [--dry-run]")
			os.Exit(1)
		}
	}

	// store.Open directly: openStore would import before we could preview.
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		fatal("%v", err)
	}
	defer st.Close()

	dir := workspace.LegacyDir()
	rep, err := workspace.Import(st, dir, worktree.IsWorktree, dryRun)
	if err != nil {
		fatal("%v", err)
	}
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	if len(rep.Imported)+len(rep.Skipped) == 0 {
		fmt.Printf("ws: no JSON records in %s; nothing to import\n", dir)
		return
	}
	fmt.Printf("ws: %s %d records from %s into %s\n", verb, len(rep.Imported), dir, st.Path)
	printNames("already in the database", rep.Skipped)
	printNames("worktree missing (flagged; ws prune will offer to remove them)", rep.Missing)
	if rep.MovedTo != "" {
		fmt.Printf("ws: the JSON records are kept in %s\n", rep.MovedTo)
	} else if dryRun {
		fmt.Printf("ws: then %s would move to %s.bak\n", dir, strings.TrimRight(dir, "/"))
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
