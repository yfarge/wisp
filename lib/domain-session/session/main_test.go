package session

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"wisp/lib/common/testenv"
)

// The Running tests start tmux servers, which read testenv's tmux.conf
// rather than yours. Every other test asks tmux on a label where no
// server runs.
func TestMain(m *testing.M) {
	if err := os.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d", os.Getpid())); err != nil {
		panic(err)
	}
	os.Exit(testenv.Run(m))
}

// A test that doesn't start a server of its own asks tmux on a label
// where no server runs, never your default server.
func TestTmuxDefaultsToALabelWithNoServer(t *testing.T) {
	label := os.Getenv("WISP_TMUX_SOCKET")
	if label == "" || strings.Contains(label, "/") {
		t.Errorf("WISP_TMUX_SOCKET = %q, want a plain -L label", label)
	}
}
