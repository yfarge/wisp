package runs

import (
	"os"
	"strconv"
	"strings"

	"wisp/lib/gateway/tmux"
)

// OpenWindow opens a worktree's setup window (WindowName) in session, in
// dir, running setup run id with exe (`wisp setup --run <id> <address>`).
// The window carries the variables that point wisp at its state, which
// it would otherwise take from the tmux server.
func OpenWindow(session, window, dir, exe string, id int64, address string) error {
	cmd := strings.Join([]string{quote(exe), "setup", "--run", strconv.FormatInt(id, 10), quote(address)}, " ")
	return tmux.RunInWindow(session, window, dir, cmd, passThroughEnv())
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
	return env
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
