package command

import (
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

const doneUsage = `usage: wisp done [<task>] "<reason>" | wisp done [<task>] --clear`

// RunDone is `wisp done [<task>] "<reason>"` and `wisp done [<task>]
// --clear`: an agent proposes that its task be removed, with why. It only
// marks the task; the user removes it. With one argument it's the task
// you're in. An agent marks only its own task and its sub tasks. Clearing
// a task that isn't marked changes and records nothing. wispd marks it
// (POST /v1/tasks/done), as the caller, and says what to print.
func RunDone(args []string) error {
	args, clear := takeFlag(args, "--clear")
	var arg, reason string
	switch {
	case clear && len(args) <= 1:
		if len(args) == 1 {
			arg = args[0]
		}
	case !clear && len(args) == 1:
		reason = args[0]
	case !clear && len(args) == 2:
		arg, reason = args[0], args[1]
	default:
		return errs.UsageText(doneUsage)
	}
	reason = oneLineText(reason)
	if !clear && reason == "" {
		return errs.UsageText(doneUsage)
	}

	return askWispd(wire.PathDoneTask, wire.Done{TaskRef: wire.TaskRef{Ref: arg}, Reason: reason, Clear: clear})
}
