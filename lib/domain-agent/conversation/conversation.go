package conversation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation/internal/db"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// ErrNoConversation is returned when the pane's agent has no conversation
// wisp knows of, so there's nothing to name.
var ErrNoConversation = errs.New(errs.NotFound, "this pane's agent has no conversation to name")

// openAgent is the pane's open agent, which every write here is for.
func openAgent(q sqlite.Tx, paneID pane.ID) (agent.ID, error) {
	id, ok, err := agent.CurrentIn(q, paneID)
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
func latest(q sqlite.Tx, agentID agent.ID) (string, error) {
	sessionID, err := db.New(q).LatestSession(background, string(agentID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sessionID, err
}

// target is the conversation a write about sessionID goes to: that
// conversation of the pane's open agent, created on its first write, or
// with sessionID "" the one the agent is in. ok is false when there's no
// such conversation.
func target(q sqlite.Tx, paneID pane.ID, sessionID string, at time.Time) (agentID agent.ID, session string, ok bool, err error) {
	agentID, err = openAgent(q, paneID)
	if err != nil {
		return "", "", false, err
	}
	if sessionID == "" {
		sessionID, err = latest(q, agentID)
		return agentID, sessionID, err == nil && sessionID != "", err
	}
	err = db.New(q).EnsureConversation(background, db.EnsureConversationParams{
		AgentID: string(agentID), SessionID: sessionID, StartedAt: stamp(at),
	})
	return agentID, sessionID, err == nil, err
}

// New records the conversation a pane's agent is in when it starts one (a
// new agent, /clear or /resume), or when the 5-second check finds it in
// another. When it's another conversation than the one known, it becomes
// the agent's current one and starts with nothing known, so its transcript,
// title, recap and exchange are read afresh; the same conversation keeps
// them. What's given is then stored as save stores it.
func New(st *sqlite.Store, paneID pane.ID, a agent.Info) error {
	return NewIn(st.DB, paneID, a, time.Time{})
}

// NewIn is New in the caller's transaction, as of at: the time the hook
// ran, which a conversation it enters starts at. A zero at is now.
func NewIn(q sqlite.Tx, paneID pane.ID, a agent.Info, at time.Time) error {
	if a.SessionID != "" {
		agentID, err := openAgent(q, paneID)
		if err != nil {
			return err
		}
		cur, err := latest(q, agentID)
		if err != nil {
			return err
		}
		if cur != a.SessionID {
			if err := db.New(q).EnterConversation(background, db.EnterConversationParams{
				AgentID: string(agentID), SessionID: a.SessionID, StartedAt: stamp(at),
			}); err != nil {
				return err
			}
		}
	}
	return save(q, paneID, a, at)
}

// EnteredAfter reports whether the pane's open agent entered a
// conversation after at: a SessionStart older than that is late, and
// changes neither the agent's conversation nor its resume command.
func EnteredAfter(q sqlite.Tx, paneID pane.ID, at time.Time) (bool, error) {
	agentID, err := openAgent(q, paneID)
	if err != nil {
		return false, err
	}
	last, err := db.New(q).LatestStart(background, string(agentID))
	return last != "" && sqlite.Stamp(at) < last, err
}

// stamp is at as stored, now when it is zero.
func stamp(at time.Time) string {
	if at.IsZero() {
		return sqlite.Now()
	}
	return sqlite.Stamp(at)
}

// save stores what's given; empty fields keep their old values.
func save(q sqlite.Tx, paneID pane.ID, a agent.Info, at time.Time) error {
	agentID, sessionID, ok, err := target(q, paneID, a.SessionID, at)
	if err != nil || !ok {
		return err
	}
	return db.New(q).SaveConversation(background, saveParams(agentID, sessionID, a))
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
func GetTitles(st *sqlite.Store, paneID pane.ID, about string) (Titles, error) {
	return GetTitlesIn(st.DB, paneID, about)
}

// GetTitlesIn is GetTitles in the caller's transaction.
func GetTitlesIn(q sqlite.Tx, paneID pane.ID, about string) (Titles, error) {
	var t Titles
	goal, _, _ := strings.Cut(about, " · ")
	agentID, sessionID, ok, err := target(q, paneID, "", time.Time{})
	if err != nil {
		t.Goal = strings.TrimSpace(goal)
		return t, err
	}
	if !ok {
		t.Goal = strings.TrimSpace(goal)
		return t, ErrNoConversation
	}
	row, err := db.New(q).TitlesOf(background, db.TitlesOfParams{AgentID: string(agentID), SessionID: sessionID})
	t = titlesFromRow(row)
	t.Goal = strings.TrimSpace(goal)
	return t, err
}

// TitleChecked records that the pane's agent was reminded to name its
// conversation while the task's goal was goal.
func TitleChecked(st *sqlite.Store, paneID pane.ID, goal string) error {
	return TitleCheckedIn(st.DB, paneID, goal)
}

// TitleCheckedIn is TitleChecked in the caller's transaction.
func TitleCheckedIn(q sqlite.Tx, paneID pane.ID, goal string) error {
	agentID, sessionID, err := current(q, paneID)
	if err != nil {
		return err
	}
	return db.New(q).SetTitleChecked(background, db.SetTitleCheckedParams{
		Goal: sqlite.Value(goal), AgentID: string(agentID), SessionID: sessionID,
	})
}

// AskTitle records the name a pane's agent asked for.
func AskTitle(st *sqlite.Store, paneID pane.ID, title string) error {
	agentID, sessionID, err := current(st.DB, paneID)
	if err != nil {
		return err
	}
	return db.New(st.DB).SetTitleAsked(background, db.SetTitleAskedParams{
		Title: sqlite.Value(title), AgentID: string(agentID), SessionID: sessionID,
	})
}

// TitleSet records that wisp set the conversation's name to title: the
// picker shows it at once, and the ask is done.
func TitleSet(st *sqlite.Store, paneID pane.ID, title string) error {
	return TitleSetIn(st.DB, paneID, title)
}

// TitleSetIn is TitleSet in the caller's transaction.
func TitleSetIn(q sqlite.Tx, paneID pane.ID, title string) error {
	agentID, sessionID, err := current(q, paneID)
	if err != nil {
		return err
	}
	return db.New(q).SetTitle(background, db.SetTitleParams{
		Title: sqlite.Value(title), AgentID: string(agentID), SessionID: sessionID,
	})
}

// current is the conversation a pane's agent is in, which a title write goes
// to.
func current(q sqlite.Tx, paneID pane.ID) (agent.ID, string, error) {
	agentID, sessionID, ok, err := target(q, paneID, "", time.Time{})
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "", "", ErrNoConversation
	}
	return agentID, sessionID, nil
}

// SaveTranscript stores what was read from a transcript at the end of a
// turn: the exchange and recap as they are now (an empty recap clears an
// out-of-date one), and the title when there is one.
func SaveTranscript(st *sqlite.Store, paneID pane.ID, a agent.Info) error {
	agentID, sessionID, ok, err := target(st.DB, paneID, a.SessionID, time.Time{})
	if err != nil || !ok {
		return err
	}
	return db.New(st.DB).SaveTranscriptOf(background, transcriptParams(agentID, sessionID, a))
}

// TranscriptsOf lists the distinct transcript files of every conversation of
// every agent in a task. It reads agent's table for each conversation's
// task: a join of two folders of domain-agent.
func TranscriptsOf(q sqlite.Tx, taskID qid.Qid) ([]string, error) {
	paths, err := db.New(q).TranscriptsOfTask(background, string(taskID))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range paths {
		out = append(out, sqlite.Text(p))
	}
	return out, nil
}

// Latest is each agent's newest conversation, ordered as ConversationOfPane
// orders them: started_at, then rowid. An agent with no conversation has no
// entry. It runs in the caller's transaction, so a read of several owners'
// tables sees one moment.
func Latest(q sqlite.Tx, ids []agent.ID) (map[agent.ID]agent.Info, error) {
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = string(id)
	}
	rows, err := db.New(q).LatestConversations(background, keys)
	if err != nil {
		return nil, err
	}
	latest := make(map[agent.ID]agent.Info, len(rows))
	for _, r := range rows {
		latest[agent.ID(r.AgentID)] = infoFromLatestRow(r)
	}
	return latest, nil
}
