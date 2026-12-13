package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"wisp/lib/common/errs"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

const titleUsage = `usage: wisp title "<name>"`

// RunTitle handles `wisp title "<name>"`: an agent, or you, names the
// conversation of the agent open in the caller's pane, which the picker and
// notifications show. Claude Code lets a hook name a conversation only as a
// prompt arrives, so wisp's UserPromptSubmit hook sets it on the user's next
// message. An agent keeps its conversation's name current, so a name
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

// titleReminder is what wisp tells an agent, with the user's message, so it
// keeps its conversation's name current: shown is the name now, and goal
// the task's goal when it changed since the last reminder, else "".
func titleReminder(shown, goal string) string {
	msg := "wisp: "
	if goal != "" {
		msg += fmt.Sprintf("your task's goal is now %q. ", goal)
	}
	if shown != "" {
		msg += fmt.Sprintf("Your conversation is named %q. ", shown)
	}
	return msg + `If that doesn't say what this conversation is doing now, name it with wisp title "<name>" (at most 30 characters), once you know.`
}

// applyTitle, in the UserPromptSubmit hook, names the conversation as its
// agent asked: the hook's answer to Claude Code sets it, as /rename would.
// With no name asked for, it reminds the agent to name it with the first
// message of a conversation and the first after the task's goal changes.
func applyTitle(st *sqlite.Store, taskID task.ID, paneID pane.ID, w io.Writer) {
	t, err := task.GetTask(st, taskID)
	if err != nil {
		return
	}
	ts, err := conversation.GetTitles(st, paneID, t.About)
	if err != nil {
		return
	}
	out := map[string]string{"hookEventName": "UserPromptSubmit"}
	switch {
	case ts.Pending != "":
		out["sessionTitle"] = ts.Pending
	case !ts.Checked:
		out["additionalContext"] = titleReminder(ts.Shown, "")
	case ts.Goal != ts.CheckedGoal:
		out["additionalContext"] = titleReminder(ts.Shown, ts.Goal)
	default:
		return
	}
	answer, err := json.Marshal(map[string]any{"hookSpecificOutput": out})
	if err != nil {
		return
	}
	if _, err := fmt.Fprintln(w, string(answer)); err != nil {
		return
	}
	if ts.Pending != "" {
		logErr("recording the conversation's title", conversation.TitleSet(st, paneID, ts.Pending))
	}
	logErr("recording the title reminder", conversation.TitleChecked(st, paneID, ts.Goal))
}
