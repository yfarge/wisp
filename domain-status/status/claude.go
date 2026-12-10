package status

import (
	"fmt"
	"strings"

	"wisp/gateway/claude"
)

// Kind is what a hook event does to the pane.
type Kind int

const (
	KindIgnore Kind = iota
	KindSet         // set Status and Reason
	KindStop        // a turn finished: done, or idle if you're looking at the pane
	KindClear       // the session ended: no status
)

// Action is what to do for a hook event.
type Action struct {
	Kind   Kind
	Status Status
	Reason string
}

// Map turns a hook event into an action on the pane's status.
func Map(event string, in claude.Input) Action {
	set := func(s Status, reason string) Action { return Action{Kind: KindSet, Status: s, Reason: reason} }
	switch event {
	case "UserPromptSubmit", "PostToolUse":
		return set(Working, "")
	case "PostToolUseFailure": // PostToolUse fires only for a tool that succeeded
		if !in.IsInterrupt {
			return set(Working, "")
		}
	case "PreToolUse":
		if in.ToolName == "AskUserQuestion" {
			return set(NeedsYou, ReasonQuestion)
		}
	case "PermissionRequest":
		return set(NeedsYou, ReasonApproval)
	case "Notification":
		switch in.NotificationType {
		case "permission_prompt":
			return set(NeedsYou, ReasonApproval)
		case "elicitation_dialog", "elicitation_url_dialog":
			return set(NeedsYou, ReasonQuestion)
		case "elicitation_response", "elicitation_complete":
			return set(Working, "") // you answered; the tool runs on
		}
	case "Stop":
		return Action{Kind: KindStop, Status: Done}
	case "StopFailure":
		reason := ReasonFailed
		if e := errorText(in.Error); e != "" {
			reason += ": " + e
		}
		return set(NeedsYou, reason)
	case "SessionStart":
		if in.Source != "compact" { // compaction happens mid-turn
			return set(Idle, "")
		}
	case "SessionEnd":
		return Action{Kind: KindClear}
	}
	return Action{Kind: KindIgnore}
}

func errorText(v any) string {
	switch e := v.(type) {
	case nil:
		return ""
	case string:
		return e
	case map[string]any:
		for _, k := range []string{"type", "code", "message"} {
			if s, ok := e[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return strings.Trim(fmt.Sprint(v), "{}[]")
}

// Correct checks a pane's status against what Claude itself reports, and
// returns the corrected status and whether it changed. It catches what
// fires no hook, like an Esc interrupt or a dismissed dialog.
func Correct(cur Status, curReason string, a claude.Agent) (Status, string, bool) {
	keep := func() (Status, string, bool) { return cur, curReason, false }
	to := func(s Status, reason string) (Status, string, bool) { return s, reason, true }

	if a.WaitingFor != "" {
		if cur == NeedsYou {
			return keep()
		}
		switch a.WaitingFor {
		case "input needed", "dialog open":
			return to(NeedsYou, ReasonQuestion)
		}
		return to(NeedsYou, ReasonApproval)
	}
	switch a.Status {
	case "busy":
		if cur == NeedsYou || cur == Working {
			return keep()
		}
		return to(Working, "")
	case "idle":
		switch {
		case cur == Working:
			return to(Done, "")
		case cur == NeedsYou && (curReason == ReasonApproval || curReason == ReasonQuestion):
			return to(Idle, "")
		case cur == None:
			return to(Idle, "")
		}
	}
	return keep()
}

// PaneOf finds the tmux pane a process runs in by following its parents
// up to a pane's shell. parents maps pid to parent pid; panePids maps each
// pane's shell pid to its %N.
func PaneOf(pid int, parents map[int]int, panePids map[int]string) string {
	for i := 0; i < 64 && pid > 1; i++ {
		if p, ok := panePids[pid]; ok {
			return p
		}
		pid = parents[pid]
	}
	return ""
}
