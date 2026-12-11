package view

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/testenv"
)

// The Gather tests start tmux servers, which read testenv's tmux.conf
// rather than yours. Each test that wants one names its own -L server;
// any other tmux call goes to a socket in an empty folder, where no server
// runs or can start, never to your server.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wisp-view-test-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("WISP_TMUX_SOCKET", filepath.Join(dir, "no-server")); err != nil {
		panic(err)
	}
	code := testenv.Run(m)
	os.RemoveAll(dir)
	os.Exit(code)
}
