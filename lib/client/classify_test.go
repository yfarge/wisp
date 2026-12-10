package client

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

func dialError(errno syscall.Errno) error {
	return &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", errno)}
}

// A full listen backlog (EAGAIN) or a reset while connecting means wispd
// can't take the call now. A permission or path error is misconfiguration
// and stays as it is.
func TestClassifyDialErrors(t *testing.T) {
	for _, tc := range []struct {
		errno       syscall.Errno
		unavailable bool
	}{
		{syscall.EAGAIN, true},
		{syscall.ECONNRESET, true},
		{syscall.ECONNREFUSED, true},
		{syscall.ENOENT, true},
		{syscall.EACCES, false},
		{syscall.ENOTDIR, false},
	} {
		in := dialError(tc.errno)
		got := classify(in)
		if errors.Is(got, ErrUnavailable) != tc.unavailable {
			t.Errorf("%v: classify = %v; unavailable = %v, want %v", tc.errno, got, errors.Is(got, ErrUnavailable), tc.unavailable)
		}
		if !tc.unavailable && got != in {
			t.Errorf("%v: classify changed it to %v", tc.errno, got)
		}
	}
}
