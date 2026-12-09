package command

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"wisp/claude"
	"wisp/status"
	"wisp/store"
)

// RunTitle handles `wisp title "<name>"`: an agent names its own
// conversation, which the picker and notifications show. Claude Code lets
// a hook name a conversation only as a prompt arrives, so wisp's
// UserPromptSubmit hook sets it on the user's next message. A name the
// user gave with /rename stays.
func RunTitle(args []string) {
	if len(args) != 1 || oneLineText(args[0]) == "" {
		fmt.Fprintln(os.Stderr, `usage: wisp title "<name>"`)
		os.Exit(1)
	}
	title := oneLineText(args[0])
	if !isAgent() {
		fatal("wisp title is for an agent naming its conversation; name it yourself with /rename")
	}
	st := openStore()
	defer st.Close()
	pane := currentActor(st).Pane
	if pane == "" {
		fatal("wisp title names the conversation of an agent in a wisp task's pane; this isn't one")
	}
	a, err := status.GetAgent(st, pane)
	if err != nil {
		fatal("reading the pane's agent: %v", err)
	}
	ts, err := status.GetTitles(st, pane)
	if err != nil {
		fatal("reading the pane's agent: %v", err)
	}
	if named := usersName(a.TranscriptPath, ts.Set); named != "" {
		fmt.Printf("wisp: the user named this conversation %q; their name stays\n", named)
		return
	}
	if err := status.AskTitle(st, pane, title); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("wisp: this conversation is named %q from the user's next message\n", title)
}

// usersName is the name the user gave the conversation since wisp last
// named it, with /rename: "" when they haven't.
func usersName(transcriptPath, set string) string {
	if transcriptPath == "" {
		return ""
	}
	if named := claude.ReadTranscript(transcriptPath).Named; named != set {
		return named
	}
	return ""
}

// applyTitle, in the UserPromptSubmit hook, names the conversation as its
// agent asked: the hook's answer to Claude Code sets it, as /rename would.
// An ask the user's own rename came after is dropped.
func applyTitle(st *store.Store, paneID, transcriptPath string, w io.Writer) {
	ts, err := status.GetTitles(st, paneID)
	if err != nil || ts.Pending == "" {
		return
	}
	if usersName(transcriptPath, ts.Set) != "" {
		logErr("dropping the agent's title", status.DropTitle(st, paneID))
		return
	}
	answer, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "UserPromptSubmit", "sessionTitle": ts.Pending}})
	if err != nil {
		return
	}
	if _, err := fmt.Fprintln(w, string(answer)); err != nil {
		return
	}
	logErr("recording the conversation's title", status.TitleSet(st, paneID, ts.Pending))
}
