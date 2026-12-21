package runs

import (
	"os"
	"strings"

	"wisp/lib/common/shellquote"
	"wisp/lib/gateway/tmux"
)

// OpenWindow opens a worktree's setup window (WindowName) in session, in
// dir, running setup run id with exe (`wisp _setup <qid> <address>`),
// which reports the run to wispd. The window carries the variables that
// point wisp at its state, which it would otherwise take from the tmux
// server.
func OpenWindow(session, window, dir, exe string, id ID, address string) error {
	cmd := strings.Join([]string{shellquote.Quote(exe), "_setup", shellquote.Quote(string(id)), shellquote.Quote(address)}, " ")
	return tmux.RunInWindow(session, window, dir, cmd, passThroughEnv())
}

// IsWindowCommand reports whether a pane's start command, as tmux keeps
// it, is the one OpenWindow runs: the setup window's process.
func IsWindowCommand(cmd string) bool {
	return strings.Contains(cmd, " _setup ")
}

// passThroughEnv carries the variables that point wisp at its state into a
// new tmux window, which otherwise gets the tmux server's environment.
func passThroughEnv() map[string]string {
	env := map[string]string{}
	for _, k := range []string{"XDG_STATE_HOME", "WISP_STATE_DIR", "WISP_TMUX_SOCKET"} {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	testWindowEnv(env)
	return env
}
