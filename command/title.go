package command

import (
	"errors"
	"fmt"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
)

const titleUsage = `usage: wisp title "<name>"`

// RunTitle handles `wisp title "<name>"`: an agent, or you, names the
// conversation of the agent open in the caller's pane, which the picker and
// notifications show. Claude Code lets a hook name a conversation only as a
// prompt arrives, so wisp's UserPromptSubmit hook sets it on the user's next
// message (report.TitleAnswer). An agent keeps its conversation's name current, so a name
// replaces any earlier one, a /rename's included.
func RunTitle(args []string) error {
	if len(args) != 1 || oneLineText(args[0]) == "" {
		return errs.UsageText(titleUsage)
	}
	title := oneLineText(args[0])
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	notAnAgentsPane := errs.New(errs.NotFound, "wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
	paneID := currentActor(st).Pane
	if paneID == "" {
		return notAnAgentsPane
	}
	if err := conversation.AskTitle(st, pane.ID(paneID), title); err != nil {
		if errors.Is(err, conversation.ErrNoConversation) {
			return errs.New(errs.NotFound, "wisp title names the conversation of this pane's agent, which has none yet")
		}
		return err
	}
	fmt.Printf("wisp: this conversation is named %q from the user's next message\n", title)
	return nil
}
