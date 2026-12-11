package command

import (
	"fmt"
	"os"

	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/sqlite"
)

// RunDB handles `wisp db <subcommand>`.
func RunDB(args []string) {
	if len(args) < 1 || args[0] != "restore" || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: wisp db restore [backup]")
		os.Exit(1)
	}
	exitOn(refuseAgent(caller(), "database", "restore", policycheck.Facts{}))

	path := sqlite.DefaultPath()
	backup := ""
	if len(args) == 2 {
		backup = args[1]
	} else {
		latest, err := sqlite.BackupToRestore(path)
		if err != nil {
			fatal("%v", err)
		}
		backup = latest
	}

	// Not openStore: the database may be damaged, and its daily backup
	// would become the newest backup, a copy of the database being replaced.
	replaced, err := sqlite.Restore(path, backup)
	if err != nil {
		fatal("restoring %s: %v", backup, err)
	}
	fmt.Printf("wisp: restored %s from %s\n", path, backup)
	if replaced != "" {
		fmt.Printf("wisp: the database it replaced is kept at %s\n", replaced)
	}
}
