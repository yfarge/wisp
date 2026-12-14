package command

import (
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

const aboutUsage = `usage: wisp about [<task>] "<outcome>" | wisp about [<task>] --clear`

// RunAbout is `wisp about [<task>] "<outcome>"` and `wisp about [<task>]
// --clear`: a task's one-line outcome, shown in the picker, wisp list and
// wisp info. With one argument it's the outcome of the task you're in. An
// agent sets only its own task's and its sub tasks'. wispd sets it
// (POST /v1/tasks/about), as the caller, and says what to print.
func RunAbout(args []string) error {
	args, clear := takeFlag(args, "--clear")
	var arg, text string
	switch {
	case clear && len(args) <= 1:
		if len(args) == 1 {
			arg = args[0]
		}
	case !clear && len(args) == 1:
		text = args[0]
	case !clear && len(args) == 2:
		arg, text = args[0], args[1]
	default:
		return errs.UsageText(aboutUsage)
	}
	text = oneLineText(text)
	if !clear && text == "" {
		return errs.UsageText(aboutUsage)
	}
	return askWispd(wire.PathAboutTask, wire.About{TaskRef: wire.TaskRef{Ref: arg}, Text: text, Clear: clear})
}

// oneLineText is s on one line: it's a line, so newlines and runs of
// spaces become one space.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
