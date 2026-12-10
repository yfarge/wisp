package caller_test

import (
	"net"
	"os"
	"testing"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/client/clienttest"
)

func TestPeerOfReadsTheConnectingProcess(t *testing.T) {
	p := clienttest.Paths(t)
	ln, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	dialed, err := net.Dial("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer dialed.Close()
	c, ok := <-accepted
	if !ok {
		t.Fatal("accept failed")
	}
	defer c.Close()

	peer, err := caller.PeerOf(c)
	if err != nil {
		t.Fatal(err)
	}
	if want := (caller.Peer{UID: os.Getuid(), PID: os.Getpid()}); peer != want {
		t.Fatalf("PeerOf = %+v, want %+v", peer, want)
	}
}

func TestPeerOfRefusesAConnThatIsntUnix(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if peer, err := caller.PeerOf(a); err == nil {
		t.Fatalf("PeerOf(net.Pipe) = %+v, want an error", peer)
	}
}
