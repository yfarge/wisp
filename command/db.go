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
func RunDB(args []string) error {
	if len(args) < 1 || args[0] != "restore" || len(args) > 2 {
		return errs.UsageText(dbUsage)
	}
	if err := refuseAgent(caller(), "database", "restore", policycheck.Facts{}); err != nil {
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

	// Not openStore: the database may be damaged, and its daily backup
	// would become the newest backup, a copy of the database being replaced.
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
