package command

import (
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

const titleUsage = `usage: wisp title "<name>"`

// RunTitle handles `wisp title "<name>"`: an agent, or you, names the
// conversation of the agent open in the caller's pane, which the picker and
// notifications show. Claude Code lets a hook name a conversation only as a
// prompt arrives, so wisp's UserPromptSubmit hook sets it on the user's next
// message (report.TitleAnswer). An agent keeps its conversation's name current, so a name
// replaces any earlier one, a /rename's included. wispd names it
// (POST /v1/agents/title), for the agent in the pane it decides is the
// caller's, and says what to print.
func RunTitle(args []string) error {
	if len(args) != 1 || oneLineText(args[0]) == "" {
		return errs.UsageText(titleUsage)
	}
	return askWispd(wire.PathTitle, wire.Title{Name: oneLineText(args[0])})
}
