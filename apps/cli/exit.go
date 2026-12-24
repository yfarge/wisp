package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
)

// exitCodes is each code's exit code. Every failure exits 1 (stage 4,
// Decision 3); none may be 2, which Claude Code reads as "block".
var exitCodes = map[errs.Code]int{
	errs.Usage:           1,
	errs.NotFound:        1,
	errs.RefusedForAgent: 1,
	errs.Conflict:        1,
	errs.Parked:          1,
	errs.Internal:        1,
}

// ExitCode is 0 for nil, else the exit code of err's code. A code not in the
// table exits 1.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if n, ok := exitCodes[errs.CodeOf(err)]; ok {
		return n
	}
	return 1
}

// Message is the text to print on stderr for err. Quiet and Plain count only
// on the outermost error, so wrapping a usage error prints the wrapper's text.
func Message(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*errs.Error); ok {
		if e.Quiet {
			return ""
		}
		if e.Plain {
			return e.Error() + "\n"
		}
	}
	return "wisp: " + err.Error() + "\n"
}

// Finish writes Message(err) to stderr, with agentHint's line at a
// terminal, and returns ExitCode(err).
func Finish(err error, stderr io.Writer) int {
	if msg := Message(err); msg != "" {
		fmt.Fprint(stderr, msg)
		if f, ok := stderr.(*os.File); ok && term.IsTerminal(f.Fd()) {
			fmt.Fprint(stderr, agentHint(err))
		}
	}
	return ExitCode(err)
}

// agentHint explains a refusal to someone whose terminal carries an
// agent's variables, as one opened by an app that an agent started does:
// "" for any other error, or with none of them set. Finish shows it only
// at a terminal, where you type; an agent's commands write to a pipe, and
// the hint would tell it how to pass for you.
func agentHint(err error) string {
	if errs.CodeOf(err) != errs.RefusedForAgent {
		return ""
	}
	var set []string
	for _, name := range []string{actor.EnvAIAgent, actor.EnvToken} {
		if os.Getenv(name) != "" {
			set = append(set, name)
		}
	}
	if len(set) == 0 {
		return ""
	}
	verb := "is"
	if len(set) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("wisp: this terminal looks like an agent's, since %s %s set in it; if you aren't one, run: unset %s\n",
		strings.Join(set, " and "), verb, strings.Join(set, " "))
}
