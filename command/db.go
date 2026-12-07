package command

import (
	"fmt"
	"os"

	"ws/store"
)

// RunDB handles `ws db <subcommand>`.
func RunDB(args []string) {
	if len(args) < 1 || args[0] != "restore" || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: ws db restore [backup]")
		os.Exit(1)
	}

	path := store.DefaultPath()
	backup := ""
	if len(args) == 2 {
		backup = args[1]
	} else {
		latest, err := store.LatestBackup(path)
		if err != nil {
			fatal("%v", err)
		}
		backup = latest
	}

	// Never open the database here: it may be the damaged file.
	replaced, err := store.Restore(path, backup)
	if err != nil {
		fatal("restoring %s: %v", backup, err)
	}
	fmt.Printf("ws: restored %s from %s\n", path, backup)
	if replaced != "" {
		fmt.Printf("ws: the database it replaced is kept at %s\n", replaced)
	}
}
