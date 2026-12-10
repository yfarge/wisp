// Package clienttest holds test helpers for packages that talk to wispd.
package clienttest

import (
	"net"
	"net/http"
	"os"
	"testing"

	"wisp/lib/client"
)

// Paths returns wispd's file paths in a folder of the test's own. macOS
// limits a socket path to 104 bytes, so when t.TempDir() is too deep it
// uses a short folder under /tmp, removed when the test ends.
func Paths(t testing.TB) client.Paths {
	t.Helper()
	p := client.PathsIn(t.TempDir())
	if p.Check() == nil {
		return p
	}
	dir, err := os.MkdirTemp("/tmp", "wd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return client.PathsIn(dir)
}

// Stub serves h on Paths(t).Socket with a plain http.Server, closed when the test ends.
func Stub(t testing.TB, h http.Handler) client.Paths {
	t.Helper()
	p := Paths(t)
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return p
}
