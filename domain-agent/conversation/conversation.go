package conversation

import (
	"strings"

	"wisp/domain-agent/agent"
	"wisp/gateway/sqlite"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// New records the conversation a pane's agent is in when it
// starts one (a new agent, /clear or /resume), or when the 5-second check
// finds it in another. When it's another conversation than the one known,
// that one's transcript, title, recap and exchange go with it; resuming
// the same conversation keeps them.
func New(st *sqlite.Store, paneID string, a agent.Info) error {
	if _, err := st.DB.Exec(`UPDATE panes SET transcript_path = NULL, title = NULL, recap = NULL,
		recap_at = NULL, last_prompt = NULL, last_reply = NULL, title_pending = NULL, title_set = NULL,
		title_goal = NULL
		WHERE id = ? AND ? != '' AND COALESCE(agent_session_id, '') != ?`, paneID, a.SessionID, a.SessionID); err != nil {
		return err
	}
	return agent.Save(st, paneID, a)
}

// Titles is wisp's part in naming a pane's conversation.
type Titles struct {
	Pending string // the name its agent asked for, not set yet
	Shown   string // the name the picker shows now
	Goal    string // the task's goal: its outcome line before " · "
	// Checked is whether the agent was reminded of, or set, the name since
	// the conversation began, and CheckedGoal the task's goal then.
	Checked     bool
	CheckedGoal string
}

// GetTitles reads a pane's Titles.
func GetTitles(st *sqlite.Store, paneID string) (Titles, error) {
	var t Titles
	var about string
	err := st.DB.QueryRow(`SELECT COALESCE(p.title_pending, ''), COALESCE(p.title, ''),
		COALESCE(t.about, ''), p.title_goal IS NOT NULL, COALESCE(p.title_goal, '')
		FROM panes p JOIN tasks t ON t.id = p.task_id WHERE p.id = ?`, paneID).
		Scan(&t.Pending, &t.Shown, &about, &t.Checked, &t.CheckedGoal)
	goal, _, _ := strings.Cut(about, " · ")
	t.Goal = strings.TrimSpace(goal)
	return t, err
}

// TitleChecked records that the pane's agent was reminded to name its
// conversation while the task's goal was goal.
func TitleChecked(st *sqlite.Store, paneID, goal string) error {
	_, err := st.DB.Exec(`UPDATE panes SET title_goal = ? WHERE id = ?`, goal, paneID)
	return err
}

// AskTitle records the name a pane's agent asked for.
func AskTitle(st *sqlite.Store, paneID, title string) error {
	_, err := st.DB.Exec(`UPDATE panes SET title_pending = ? WHERE id = ?`, title, paneID)
	return err
}

// TitleSet records that wisp set the conversation's name to title: the
// picker shows it at once, and the ask is done.
func TitleSet(st *sqlite.Store, paneID, title string) error {
	_, err := st.DB.Exec(`UPDATE panes SET title = ?, title_set = ?, title_pending = NULL WHERE id = ?`,
		title, title, paneID)
	return err
}

// SaveTranscript stores what was read from a transcript at the end of a
// turn: the exchange and recap as they are now (an empty recap clears an
// out-of-date one), and the title when there is one.
func SaveTranscript(st *sqlite.Store, paneID string, a agent.Info) error {
	var recapAt any
	if !a.RecapAt.IsZero() {
		recapAt = sqlite.Stamp(a.RecapAt)
	}
	_, err := st.DB.Exec(`UPDATE panes SET
		agent_session_id = COALESCE(?, agent_session_id),
		transcript_path  = COALESCE(?, transcript_path),
		title            = COALESCE(?, title),
		recap = ?, recap_at = ?, last_prompt = ?, last_reply = ?
		WHERE id = ?`,
		nullIfEmpty(a.SessionID), nullIfEmpty(a.TranscriptPath), nullIfEmpty(a.Title),
		nullIfEmpty(a.Recap), recapAt, nullIfEmpty(a.LastPrompt), nullIfEmpty(a.LastReply), paneID)
	return err
}
