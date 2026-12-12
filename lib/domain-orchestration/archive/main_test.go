package archive

import (
	"fmt"
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

// Every tmux call goes to a label of the tests' own, never your default
// server: here one where no server runs, and in the tests that start
// tmux, a private server each (tmuxServer), which ends with its test.
func TestMain(m *testing.M) {
	if err := os.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d", os.Getpid())); err != nil {
		panic(err)
	}
	os.Exit(testenv.Run(m))
}
