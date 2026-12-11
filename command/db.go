package command

import (
	"fmt"

	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/sqlite"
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

	path := sqlite.DefaultPath()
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
