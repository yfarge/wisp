//go:build wisptest

package command

import (
	"errors"
	"os"

	"wisp/lib/client"
)

// duringRestore writes to the file WISP_TEST_DURING_RESTORE names, in a
// test build of wisp run with it set, whether wispd's lock at lock is
// held as wisp db restore restores: "held" when a second hold of it is
// refused, else "free". A file it can't write records nothing.
func duringRestore(lock string) {
	p := os.Getenv("WISP_TEST_DURING_RESTORE")
	if p == "" {
		return
	}
	state := "free"
	l, err := client.HoldLock(lock)
	switch {
	case errors.Is(err, client.ErrLockHeld):
		state = "held"
	case err == nil:
		_ = l.Release()
	}
	_ = os.WriteFile(p, []byte(state), 0o600)
}
