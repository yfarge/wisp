package caller

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// xucredVersion is XUCRED_VERSION from <sys/ucred.h>, which x/sys doesn't export.
const xucredVersion = 0

// peerOfFD asks the kernel for the uid and pid of the process that connected fd.
// It refuses a credential layout it doesn't know rather than trust its uid.
func peerOfFD(fd int) (Peer, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return Peer{}, err
	}
	if cred.Version != xucredVersion {
		return Peer{}, fmt.Errorf("peer credentials are version %d, want %d", cred.Version, xucredVersion)
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return Peer{}, err
	}
	return Peer{UID: int(cred.Uid), PID: pid}, nil
}
