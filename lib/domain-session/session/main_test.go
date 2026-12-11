package session

import (
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

// The Running tests start tmux servers, which read testenv's tmux.conf
// rather than yours.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
