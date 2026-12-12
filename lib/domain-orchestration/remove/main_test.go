package remove

import (
	"fmt"
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

// Every tmux call goes to a label of the tests' own, never your default
// server: here one where no server runs, and in the tests that start
// tmux (tmux_test.go), a private server each (tmuxServer), which ends
// with its test. testenv gives the tests an empty HOME, so git reads no
// config of yours; the tests' commits get their author and committer
// from the environment instead.
func TestMain(m *testing.M) {
	for k, v := range map[string]string{
		"WISP_TMUX_SOCKET": fmt.Sprintf("wisp-no-server-%d", os.Getpid()),
		"GIT_AUTHOR_NAME":  "t", "GIT_AUTHOR_EMAIL": "t@t",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t",
	} {
		if err := os.Setenv(k, v); err != nil {
			panic(err)
		}
	}
	os.Exit(testenv.Run(m))
}
