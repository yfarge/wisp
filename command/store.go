package command

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"wisp/config"
	"wisp/store"
	"wisp/task"
	"wisp/worktree"
)

// openStore opens wisp.db for a command, and stops with the recovery steps
// when it's damaged. The first time, it imports the old JSON records and
// moves them aside; once a day it writes a backup.
func openStore() *store.Store {
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		fatal("%v", err)
	}
	if err := st.Check(); err != nil {
		st.Close()
		fatal("%v", err)
	}
	if dir := task.LegacyDir(); dirExists(dir) {
		rep, err := task.Import(st, dir, worktree.IsWorktree, false)
		if err != nil {
			fatal("importing workspace records from %s: %v", dir, err)
		}
		// MovedTo is "" when another wisp imported them while this one
		// waited; that one reports, and adopts.
		if rep.MovedTo != "" {
			fmt.Fprintf(os.Stderr, "wisp: imported %d workspace records into %s", len(rep.Imported), st.Path)
			if len(rep.Missing) > 0 {
				fmt.Fprintf(os.Stderr, " (%d whose worktree is missing)", len(rep.Missing))
			}
			fmt.Fprintf(os.Stderr, "; the JSON records are kept in %s\n", rep.MovedTo)
			if cfg, err := config.Load(); err == nil && cfg.OldRoot != "" {
				if rep, err := task.Adopt(st, cfg.OldRoot, worktree.IsLinked, repoOf, false); err != nil {
					fmt.Fprintf(os.Stderr, "wisp: warning: adopting worktrees: %v\n", err)
				} else if len(rep.Adopted) > 0 {
					fmt.Fprintf(os.Stderr, "wisp: adopted %d %s with no record, as archived (wisp list --all shows them, wisp prune cleans up)\n", len(rep.Adopted), plural(len(rep.Adopted), "worktree", "worktrees"))
				}
			}
		}
	}
	if _, err := st.Backup(time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: daily backup failed: %v\n", err)
	}
	return st
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// repoOf is a worktree's repo: its origin remote, or with none, its main
// checkout's folder, so two local repos never look like one.
func repoOf(path string) string {
	out, err := exec.Command("git", "-C", path, "config", "--get", "remote.origin.url").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return mainCheckout(path)
	}
	return config.NormalizeRemoteURL(strings.TrimSpace(string(out)))
}
