package command

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// RunTitle handles `wisp title "<name>"`: an agent names its own
// conversation, which the picker and notifications show. Claude Code lets
// a hook name a conversation only as a prompt arrives, so wisp's
// UserPromptSubmit hook sets it on the user's next message. The agent keeps
// the name current, so it replaces any earlier one, a /rename's included.
func RunTitle(args []string) {
	if len(args) != 1 || oneLineText(args[0]) == "" {
		fmt.Fprintln(os.Stderr, `usage: wisp title "<name>"`)
		os.Exit(1)
	}
	title := oneLineText(args[0])
	if !isAgent() {
		fatal("wisp title is for an agent naming its conversation; name it yourself with /rename")
	}
	st := orExit(openStore())
	defer st.Close()
	paneID := currentActor(st).Pane
	if paneID == "" {
		fatal("wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
	}
	if err := conversation.AskTitle(st, pane.ID(paneID), title); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("wisp: this conversation is named %q from the user's next message\n", title)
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
