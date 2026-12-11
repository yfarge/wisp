package agent

import (
	"path/filepath"
	"time"

	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
)

// Record is a pane's resume command and what restore knows of it.
type Record struct {
	PaneID         pane.ID
	SessionID      string // the agent's conversation id
	Command        []string
	Cwd            string
	Tried          bool // tried in an earlier restore and never re-recorded
	TranscriptGone bool
	Duplicate      bool      // another pane resumes the same conversation
	Active         time.Time // when the pane was last used
	Live           bool      // the pane is running now, its agent in the conversation
}

// RestoreStart decides how restore starts a pane's agent. It is nil when the pane
// has no record or its program isn't on the allow list. An agent that was
// tried before, has no transcript or has another pane on its conversation
// starts fresh: fresh turns its resume command into one that starts a new
// conversation.
func RestoreStart(rec *Record, allow []string, fresh func(resume []string) []string) *snapshot.AgentStart {
	if rec == nil || len(rec.Command) == 0 || !allowed(rec.Command[0], allow) {
		return nil
	}
	if rec.Tried || rec.TranscriptGone || rec.Duplicate {
		return &snapshot.AgentStart{Command: fresh(rec.Command), Cwd: rec.Cwd, Fresh: true}
	}
	return &snapshot.AgentStart{Command: rec.Command, Cwd: rec.Cwd}
}

func allowed(program string, allow []string) bool {
	base := filepath.Base(program)
	for _, a := range allow {
		if base == a {
			return true
		}
	}
	return false
}

// Dedupe marks every pane but one on each conversation, so two panes never
// write to one conversation: a live pane keeps it, else the most recently
// active one.
func Dedupe(recs []*Record) {
	latest := map[string]*Record{}
	for _, r := range recs {
		if r.SessionID == "" {
			continue
		}
		cur, ok := latest[r.SessionID]
		if !ok || (r.Live && !cur.Live) || (r.Live == cur.Live && r.Active.After(cur.Active)) {
			latest[r.SessionID] = r
		}
	}
	for _, r := range recs {
		if r.SessionID != "" && latest[r.SessionID] != r {
			r.Duplicate = true
		}
	}
}
