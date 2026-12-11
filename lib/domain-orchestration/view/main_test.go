package view

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/testenv"
)

// The Gather tests start tmux servers, which read testenv's tmux.conf
// rather than yours. Each test that wants one names its own -L server;
// any other tmux call goes to the -L name <tempdir>/no-server, never to
// your server. tmux puts a -L name's socket in its own folder, as
// /tmp/tmux-<uid>/<name>, and with this name that path's folders don't
// exist: no server runs there, and none can start.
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
