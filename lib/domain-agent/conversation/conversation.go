package conversation

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/gateway/sqlite"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ErrNoConversation is returned when the pane's agent has no conversation
// wisp knows of, so there's nothing to name.
var ErrNoConversation = errors.New("this pane's agent has no conversation to name")

// openAgent is the pane's open agent, which every write here is for.
func openAgent(st *sqlite.Store, paneID string) (string, error) {
	id, ok, err := agent.Current(st, paneID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("pane %s has no agent", paneID)
	}
	return id, nil
}

// latest is the session id of the conversation an agent is in: the one it
// entered last. "" when it has none.
func latest(st *sqlite.Store, agentID string) (string, error) {
	var sessionID string
	err := st.DB.QueryRow(`SELECT session_id FROM conversation WHERE agent_id = ?
		ORDER BY started_at DESC, rowid DESC LIMIT 1`, agentID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sessionID, err
}

// target is the conversation a write about sessionID goes to: that
// conversation of the pane's open agent, created on its first write, or
// with sessionID "" the one the agent is in. ok is false when there's no
// such conversation.
func target(st *sqlite.Store, paneID, sessionID string) (agentID, session string, ok bool, err error) {
	agentID, err = openAgent(st, paneID)
	if err != nil {
		return "", "", false, err
	}
	if sessionID == "" {
		sessionID, err = latest(st, agentID)
		return agentID, sessionID, err == nil && sessionID != "", err
	}
	_, err = st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, ?, ?)
		ON CONFLICT (agent_id, session_id) DO NOTHING`, agentID, sessionID, sqlite.Now())
	return agentID, sessionID, err == nil, err
}

// New records the conversation a pane's agent is in when it starts one (a
// new agent, /clear or /resume), or when the 5-second check finds it in
// another. When it's another conversation than the one known, it becomes
// the agent's current one and starts with nothing known, so its transcript,
// title, recap and exchange are read afresh; the same conversation keeps
// them. What's given is then stored as save stores it.
func New(st *sqlite.Store, paneID string, a agent.Info) error {
	if a.SessionID != "" {
		agentID, err := openAgent(st, paneID)
		if err != nil {
			return err
		}
		cur, err := latest(st, agentID)
		if err != nil {
			return err
		}
		if cur != a.SessionID {
			// started_at is when the agent last entered the conversation: a
			// conversation it goes back to is its current one again.
			if _, err := st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, ?, ?)
				ON CONFLICT (agent_id, session_id) DO UPDATE SET transcript_path = NULL, name = NULL,
				name_pending = NULL, name_set = NULL, name_checked_goal = NULL, last_prompt = NULL,
				last_reply = NULL, recap = NULL, recap_at = NULL, started_at = excluded.started_at`,
				agentID, a.SessionID, sqlite.Now()); err != nil {
				return err
			}
		}
	}
	return save(st, paneID, a)
}

// save stores what's given; empty fields keep their old values.
func save(st *sqlite.Store, paneID string, a agent.Info) error {
	agentID, sessionID, ok, err := target(st, paneID, a.SessionID)
	if err != nil || !ok {
		return err
	}
	var recapAt any
	if !a.RecapAt.IsZero() {
		recapAt = sqlite.Stamp(a.RecapAt)
	}
	_, err = st.DB.Exec(`UPDATE conversation SET
		transcript_path = COALESCE(?, transcript_path),
		name            = COALESCE(?, name),
		recap           = COALESCE(?, recap),
		recap_at        = COALESCE(?, recap_at),
		last_prompt     = COALESCE(?, last_prompt),
		last_reply      = COALESCE(?, last_reply)
		WHERE agent_id = ? AND session_id = ?`,
		nullIfEmpty(a.TranscriptPath), nullIfEmpty(a.Title), nullIfEmpty(a.Recap), recapAt,
		nullIfEmpty(a.LastPrompt), nullIfEmpty(a.LastReply), agentID, sessionID)
	return err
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

// GetTitles reads the Titles of the conversation a pane's agent is in.
// about is the task's outcome line, which Goal is cut from.
func GetTitles(st *sqlite.Store, paneID, about string) (Titles, error) {
	var t Titles
	goal, _, _ := strings.Cut(about, " · ")
	t.Goal = strings.TrimSpace(goal)
	agentID, sessionID, ok, err := target(st, paneID, "")
	if err != nil {
		return t, err
	}
	if !ok {
		return t, ErrNoConversation
	}
	err = st.DB.QueryRow(`SELECT COALESCE(name_pending, ''), COALESCE(name, ''),
		name_checked_goal IS NOT NULL, COALESCE(name_checked_goal, '')
		FROM conversation WHERE agent_id = ? AND session_id = ?`, agentID, sessionID).
		Scan(&t.Pending, &t.Shown, &t.Checked, &t.CheckedGoal)
	return t, err
}

// update writes to the conversation a pane's agent is in.
func update(st *sqlite.Store, paneID, set string, args ...any) error {
	agentID, sessionID, ok, err := target(st, paneID, "")
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoConversation
	}
	_, err = st.DB.Exec(`UPDATE conversation SET `+set+` WHERE agent_id = ? AND session_id = ?`,
		append(args, agentID, sessionID)...)
	return err
}

// TitleChecked records that the pane's agent was reminded to name its
// conversation while the task's goal was goal.
func TitleChecked(st *sqlite.Store, paneID, goal string) error {
	return update(st, paneID, `name_checked_goal = ?`, goal)
}

// AskTitle records the name a pane's agent asked for.
func AskTitle(st *sqlite.Store, paneID, title string) error {
	return update(st, paneID, `name_pending = ?`, title)
}

// TitleSet records that wisp set the conversation's name to title: the
// picker shows it at once, and the ask is done.
func TitleSet(st *sqlite.Store, paneID, title string) error {
	return update(st, paneID, `name = ?, name_set = ?, name_pending = NULL`, title, title)
}

// SaveTranscript stores what was read from a transcript at the end of a
// turn: the exchange and recap as they are now (an empty recap clears an
// out-of-date one), and the title when there is one.
func SaveTranscript(st *sqlite.Store, paneID string, a agent.Info) error {
	agentID, sessionID, ok, err := target(st, paneID, a.SessionID)
	if err != nil || !ok {
		return err
	}
	var recapAt any
	if !a.RecapAt.IsZero() {
		recapAt = sqlite.Stamp(a.RecapAt)
	}
	_, err = st.DB.Exec(`UPDATE conversation SET
		transcript_path = COALESCE(?, transcript_path),
		name            = COALESCE(?, name),
		recap = ?, recap_at = ?, last_prompt = ?, last_reply = ?
		WHERE agent_id = ? AND session_id = ?`,
		nullIfEmpty(a.TranscriptPath), nullIfEmpty(a.Title),
		nullIfEmpty(a.Recap), recapAt, nullIfEmpty(a.LastPrompt), nullIfEmpty(a.LastReply), agentID, sessionID)
	return err
}
