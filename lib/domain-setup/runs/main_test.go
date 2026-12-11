package runs

import (
	"fmt"
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

// No test here starts tmux, but every tmux call goes to a label where no
// server runs, never your default server, and the setup scripts the tests
// run get an empty HOME.
func TestMain(m *testing.M) {
	if err := os.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d", os.Getpid())); err != nil {
		panic(err)
	}
	os.Exit(testenv.Run(m))
}
