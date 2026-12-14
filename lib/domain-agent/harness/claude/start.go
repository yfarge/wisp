package claude

import (
	"context"
	"strings"

	"wisp/lib/common/shellquote"
	"wisp/lib/common/stdio"
)

// StartCommand is the line typed into a pane to start an agent with
// command cmd. When Claude's adapter recognises cmd and its first word is
// a program on the PATH of ctx's run (stdio.LookPath), it is
// `<exe> agent claude -- cmd`, so wispd starts the pane's agent and the
// agent runs with its token. Any other line is typed as it is, and its
// agent starts without a token: wisp agent runs only a program, and the
// pane's shell must run a line that starts with a builtin or keyword
// (exec claude), an alias or function (a claude found on no PATH), or a
// variable (FOO=1 claude).
func StartCommand(ctx context.Context, cmd, exe string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 || strings.Contains(f[0], "=") || shellWords[f[0]] || !(Adapter{}).Recognises(f) {
		return cmd
	}
	if _, err := stdio.LookPath(ctx, f[0]); err != nil {
		return cmd
	}
	return shellquote.Quote(exe) + " agent claude -- " + cmd
}

// shellWords are the builtins and keywords that run the command after
// them: a line starting with one is the shell's to run.
var shellWords = map[string]bool{
	"exec": true, "command": true, "builtin": true, "eval": true, "source": true, ".": true,
	"time": true, "noglob": true, "nocorrect": true, "-": true,
	"if": true, "while": true, "until": true, "for": true, "case": true, "!": true,
	"{": true, "(": true, "[[": true, "coproc": true, "function": true,
}
