package testenv

import "os"

// ShellVars are the developer's shell's variables a test binary drops.
// Under Claude Code or in tmux, a test that reads the actor, or a client
// that sends it to wispd, would act as an agent (CLAUDECODE, AI_AGENT, a
// WISP_AGENT token) or name the developer's pane (TMUX, TMUX_PANE); and
// XDG_STATE_HOME and WISP_STATE_DIR could name the developer's state
// folder, with its wispd.sock and wisp.db.
var ShellVars = []string{"CLAUDECODE", "AI_AGENT", "WISP_AGENT", "CLAUDE_ENV_FILE", "TMUX", "TMUX_PANE",
	"XDG_STATE_HOME", "WISP_STATE_DIR"}

// UnsetShellVars unsets ShellVars. It is for TestMain, before m.Run, in a
// package whose tests start a wispd or a client of one. A test that wants
// one of them sets it itself.
func UnsetShellVars() {
	for _, name := range ShellVars {
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
}
