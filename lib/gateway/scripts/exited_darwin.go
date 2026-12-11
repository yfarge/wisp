package scripts

import (
	"errors"

	"golang.org/x/sys/unix"
)

// leaderExited waits for pid, a child of this process, to exit, without
// reaping it: kqueue's NOTE_EXIT. A child that is already a zombie can't
// be registered (ESRCH), which also means it has exited.
func leaderExited(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	change := []unix.Kevent_t{{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}}
	got := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, change, got, nil)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case err != nil:
			return err
		case n == 0:
			continue
		case got[0].Flags&unix.EV_ERROR != 0:
			if unix.Errno(got[0].Data) == unix.ESRCH {
				return nil
			}
			return unix.Errno(got[0].Data)
		case got[0].Fflags&unix.NOTE_EXIT != 0:
			return nil
		}
	}
}
