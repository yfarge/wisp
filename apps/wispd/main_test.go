package wispd

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/testenv"
)

// Options defaults Session and the composer to real tmux. A test that
// wants a tmux server names its own -L server; any other tmux call goes to
// the -L name <tempdir>/no-server, where no server runs and none can
// start, never to yours. testenv keeps your tmux.conf out, and drops your
// shell's agent, tmux and state variables (testenv.ShellVars).
func TestMain(m *testing.M) {
	testenv.UnsetShellVars()
	dir, err := os.MkdirTemp("", "wisp-wispd-test-")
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
