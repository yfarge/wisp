// Package caller gathers what wispd knows about a request's caller: the peer
// process at the other end of the socket, the agent token it claims, and the
// hints its headers give. It is evidence, not a verdict: api's edge
// decides who is calling from it (caller.Decide in domain-agent).
package caller

import (
	"fmt"
	"net"
)

// Peer is the process at the other end of a Unix connection, as the kernel
// reports it.
type Peer struct{ UID, PID int }

// PeerOf reads the other end of a Unix connection: LOCAL_PEERCRED and
// LOCAL_PEERPID on darwin, SO_PEERCRED on linux. Anything else is an error.
func PeerOf(c net.Conn) (Peer, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return Peer{}, fmt.Errorf("read the peer of a %T: not a Unix connection", c)
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return Peer{}, fmt.Errorf("read the peer: %w", err)
	}
	var p Peer
	var readErr error
	if err := raw.Control(func(fd uintptr) { p, readErr = peerOfFD(int(fd)) }); err != nil {
		return Peer{}, fmt.Errorf("read the peer: %w", err)
	}
	if readErr != nil {
		return Peer{}, fmt.Errorf("read the peer: %w", readErr)
	}
	return p, nil
}
