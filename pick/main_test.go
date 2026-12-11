package pick

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// pick's tests build their items and ask tmux nothing. Should one ever
// ask, it asks on a label where no server runs, so none reaches your
// default server. They start no server, so they need no testenv home
// (deplint keeps pick off common/testenv).
func TestMain(m *testing.M) {
	if err := os.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d", os.Getpid())); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// No test reaches your default tmux server.
func TestTmuxDefaultsToALabelWithNoServer(t *testing.T) {
	label := os.Getenv("WISP_TMUX_SOCKET")
	if label == "" || strings.Contains(label, "/") {
		t.Errorf("WISP_TMUX_SOCKET = %q, want a plain -L label", label)
	}
}
