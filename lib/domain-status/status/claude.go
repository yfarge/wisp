package status

import "wisp/lib/gateway/claude"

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

// Map turns a hook event into an action on the pane's status, by what
// the event signals (claude.SignalOf).
func Map(event string, in claude.Input) Action {
	set := func(s Status, reason string) Action { return Action{Kind: KindSet, Status: s, Reason: reason} }
	switch claude.SignalOf(event, in) {
	case claude.Prompted, claude.ToolRan, claude.Answered:
		return set(Working, "")
	case claude.Asked:
		return set(NeedsYou, ReasonQuestion)
	case claude.NeedsApproval:
		return set(NeedsYou, ReasonApproval)
	case claude.Stopped:
		return Action{Kind: KindStop, Status: Done}
	case claude.StopFailed:
		reason := ReasonFailed
		if e := claude.ErrorText(in.Error); e != "" {
			reason += ": " + e
		}
		return set(NeedsYou, reason)
	case claude.Started:
		return set(Idle, "")
	case claude.Ended:
		return Action{Kind: KindClear}
	}
	return Action{Kind: KindIgnore}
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
