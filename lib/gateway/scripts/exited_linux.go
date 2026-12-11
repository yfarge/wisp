package scripts

import (
	"errors"

	"golang.org/x/sys/unix"
)

// leaderExited waits for pid, a child of this process, to exit, without
// reaping it: waitid with WNOWAIT.
func leaderExited(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
