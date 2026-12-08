package command

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"wisp/config"
	"wisp/store"
	"wisp/tmux"
	"wisp/workspace"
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
	if dir := workspace.LegacyDir(); dirExists(dir) {
		rep, err := workspace.Import(st, dir, worktree.IsWorktree, false)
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
			if cfg, err := config.Load(); err == nil {
				if rep, err := workspace.Adopt(st, cfg.WorktreeDir, worktree.IsLinked, repoOf, false); err != nil {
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

// currentRepoName is the repo you're in, for resolving bare names; "" outside one.
func currentRepoName() string {
	name, err := config.DetectRepoName()
	if err != nil {
		return ""
	}
	return name
}

// resolve finds a workspace by qualified or bare name, or exits.
func resolve(st *store.Store, name string) *workspace.Workspace {
	w, err := workspace.Resolve(st, name, currentRepoName())
	if err != nil {
		fatal("%v", err)
	}
	return w
}

// currentWorkspace is the workspace of the tmux session you're in, else the
// one whose worktree holds the current folder; it exits when there's none.
func currentWorkspace(st *store.Store) *workspace.Workspace {
	all, err := workspace.List(st)
	if err != nil {
		fatal("%v", err)
	}
	if s := tmux.CurrentSession(); s != "" {
		for _, w := range all {
			if w.SessionName() == s {
				return w
			}
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		for _, w := range all {
			if cwd == w.WorktreePath || strings.HasPrefix(cwd, w.WorktreePath+string(os.PathSeparator)) {
				return w
			}
		}
	}
	fatal("not in a workspace; name one")
	return nil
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
