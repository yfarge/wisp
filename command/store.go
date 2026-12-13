package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// openStore opens wisp.db for a command, once wispd answers with this build
// (daemon): wispd has migrated it, and openStore never does. When it's
// damaged, the error holds the recovery steps. The first time, it imports
// the old JSON records and moves them aside; once a day it writes a backup.
func openStore() (*sqlite.Store, error) {
	r, err := defaultReach()
	if err != nil {
		return nil, errs.New(errs.Internal, "%w", err)
	}
	return r.openStore(context.Background())
}

// currentStore opens r's wisp.db once r's wispd answers with this build,
// without migrating it.
func (r reach) currentStore(ctx context.Context) (*sqlite.Store, error) {
	if _, err := r.daemon(ctx); err != nil {
		return nil, err
	}
	return sqlite.OpenCurrent(r.paths.DB)
}

// openStore is openStore through r.
func (r reach) openStore(ctx context.Context) (*sqlite.Store, error) {
	st, err := r.currentStore(ctx)
	if err != nil {
		return nil, err
	}
	if err := st.Check(); err != nil {
		st.Close()
		return nil, err
	}
	if dir := task.LegacyDir(); dirExists(dir) {
		rep, err := task.Import(st, dir, worktree.IsWorktree, saveOldLayout(st), false)
		if err != nil {
			st.Close()
			return nil, errs.New(errs.Internal, "importing old records from %s: %w", dir, err)
		}
		// MovedTo is "" when another wisp imported them while this one
		// waited; that one reports, and adopts.
		if rep.MovedTo != "" {
			fmt.Fprintf(os.Stderr, "wisp: imported %d old records into %s", len(rep.Imported), st.Path)
			if len(rep.Missing) > 0 {
				fmt.Fprintf(os.Stderr, " (%d whose worktree is missing)", len(rep.Missing))
			}
			fmt.Fprintf(os.Stderr, "; the JSON records are kept in %s\n", rep.MovedTo)
			if cfg, err := config.Load(); err == nil && cfg.OldRoot != "" {
				if rep, err := task.Adopt(st, cfg.OldRoot, worktree.IsLinked, func(p string) string { return repo.Of(context.Background(), p) }, saveOldLayout(st), false); err != nil {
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
	return st, nil
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// openQuietly opens p's wisp.db without migrating, for the commands tmux
// and Claude run many times a minute (quietStore). A database behind this
// build kicks wispd without waiting (kickQuietly), so wispd migrates it;
// the caller stops as it does on any error.
func openQuietly(p client.Paths, kick func() error, now time.Time) (*sqlite.Store, error) {
	st, err := sqlite.OpenCurrent(p.DB)
	var behind *sqlite.BehindError
	if errors.As(err, &behind) {
		kickQuietly(p, kick, now)
	}
	return st, err
}

// openCurrent opens the store at wispd's path without waiting for wispd:
// for a process whose wispd answered moments ago, such as _run's parent
// re-reading its run.
func openCurrent() (*sqlite.Store, error) {
	p, err := client.DefaultPaths()
	if err != nil {
		return nil, err
	}
	return sqlite.OpenCurrent(p.DB)
}
