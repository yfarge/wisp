package tmux

import (
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
