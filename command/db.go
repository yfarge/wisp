package command

import (
	"context"
	"errors"
	"fmt"
	"os"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

const dbUsage = "usage: wisp db restore [backup]"

// RunDB handles `wisp db <subcommand>`.
func RunDB(args []string) (err error) {
	if len(args) < 1 || args[0] != "restore" || len(args) > 2 {
		return errs.UsageText(dbUsage)
	}
	if err := policycheck.CheckActor(caller(), "database", "restore", policycheck.Facts{}); err != nil {
		return err
	}

	p, err := client.DefaultPaths()
	if err != nil {
		return err
	}
	// wispd holds the database open and serves what it read: restoring
	// under it would mix the two. Ask, without kicking it.
	if wispdAnswers(p.Socket) {
		return errs.New(errs.Conflict, "wispd is running: wisp daemon uninstall, then wisp db restore, then wisp install-hooks")
	}
	// One launchd has loaded may be between starts, and start again during
	// the restore. With no launchctl, nothing starts it.
	st, err := launchd.Status(os.Getuid(), launchd.Label)
	switch {
	case errors.Is(err, launchd.ErrNoLaunchctl):
	case err != nil:
		return errs.New(errs.Internal, "ask launchd whether wispd is loaded: %w", err)
	case st.Loaded:
		return errs.New(errs.Conflict, "launchd has wispd loaded: wisp daemon uninstall, then wisp db restore, then wisp install-hooks")
	}

	path := p.DB
	backup := ""
	if len(args) == 2 {
		backup = args[1]
	} else {
		latest, err := sqlite.BackupToRestore(path)
		if err != nil {
			return err
		}
		backup = latest
	}

	// wispd's lock, held while it restores: a wispd launchd starts
	// meanwhile waits for it, then gives up (7b-5 F14). One that holds it
	// already is starting or still stopping, with the database open, or is
	// another restore.
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return errs.New(errs.Internal, "%w", err)
	}
	held, err := client.HoldLock(p.Lock)
	if errors.Is(err, client.ErrLockHeld) {
		return errs.New(errs.Conflict, "wispd's lock %s is held (a wispd starting or stopping, or another wisp db restore): wait for it to finish and run wisp db restore again; if wispd keeps starting, wisp daemon uninstall first", p.Lock)
	}
	if err != nil {
		return errs.New(errs.Internal, "%w", err)
	}
	defer func() {
		if rerr := held.Release(); rerr != nil && err == nil {
			err = errs.New(errs.Internal, "%w", rerr)
		}
	}()
	duringRestore(p.Lock)

	// The database may be damaged: sqlite.Restore replaces it as a file
	// when it won't open. wispd takes the daily backup, never this.
	replaced, err := sqlite.Restore(path, backup)
	if err != nil {
		return errs.New(errs.Internal, "restoring %s: %w", backup, err)
	}
	fmt.Printf("wisp: restored %s from %s\n", path, backup)
	if replaced != "" {
		fmt.Printf("wisp: the database it replaced is kept at %s\n", replaced)
	}
	return nil
}

// wispdAnswers reports whether a wispd answers on socket within
// client.ProbeBudget, whatever its build.
func wispdAnswers(socket string) bool {
	_, err := client.New(socket, client.WithKind("cli")).Check(context.Background(), client.ProbeBudget)
	var skew *client.SkewError
	var reply *wire.Error
	return err == nil || errors.As(err, &skew) || errors.As(err, &reply)
}
