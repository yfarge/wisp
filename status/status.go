// Package status keeps each pane's status (working, needs you, done, idle)
// in wisp.db, with a status_events row for every change, and derives what
// tmux shows from it: window icons and the queue of sessions waiting on you.
package status

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"wisp/gateway/sqlite"
)

// Status is a pane's status. None means the pane has no agent reporting.
type Status string

const (
	None     Status = ""
	Working  Status = "working"
	NeedsYou Status = "needs_you"
	Done     Status = "done"
	Idle     Status = "idle"
)

// Reasons a pane needs you. A failed turn's reason is "failed: <error>".
const (
	ReasonApproval    = "approval"
	ReasonQuestion    = "question"
	ReasonFailed      = "failed"
	ReasonSetupFailed = "setup failed"
)

// Where a change came from, recorded on each status event.
const (
	SourceHook  = "hook"  // an agent's hook
	SourceCheck = "check" // the 5-second check against claude agents
	SourceFocus = "focus" // you looked at the pane
	SourceSetup = "setup" // the setup window
)

// Retention is how long status events are kept: long enough for the
// metrics to look back a quarter.
const Retention = 90 * 24 * time.Hour

// Pane is a pane's row.
type Pane struct {
	ID          string // tmux @ws_pane
	SessionID   string
	TmuxPane    string // %N while live
	Window      string // tmux window id, @N
	Agent       string
	Status      Status
	Reason      string
	StatusSince time.Time
	Seen        bool
}

// Change is a status report for one pane. SessionID, TmuxPane and Window
// register the pane if it's new and keep its place current.
type Change struct {
	PaneID    string
	SessionID string
	TmuxPane  string
	Window    string
	Agent     string
	Status    Status
	Reason    string
	Source    string
	// Expect, when set, is the status the change was decided from. The
	// change applies only while the pane still has it: the 5-second check
	// and focus decide from a row read earlier, and a hook that wrote in
	// between wins.
	Expect *Expect
}

// Expect is a pane's status as read before deciding a change.
type Expect struct {
	Status Status
	Since  time.Time // zero matches any time
}

// matches reports whether a pane's stored status and status_since are
// still the ones expected.
func (e Expect) matches(cur Status, since string) bool {
	if cur != e.Status {
		return false
	}
	at, _ := time.Parse(time.RFC3339Nano, since)
	return e.Since.IsZero() || at.Equal(e.Since)
}

// Event is one status change.
type Event struct {
	PaneID string
	At     time.Time
	From   Status
	To     Status
	Reason string
	Source string
}

func rank(s Status) int {
	switch s {
	case NeedsYou:
		return 0
	case Done:
		return 1
	case Working:
		return 2
	case Idle:
		return 3
	}
	return 4
}

// MostUrgent rolls statuses up: needs you, then done, working, idle.
func MostUrgent(ss ...Status) Status {
	best := None
	for _, s := range ss {
		if rank(s) < rank(best) {
			best = s
		}
	}
	return best
}

// Glyph is the plain icon for a status: ! approval, ? question, ✗ failed,
// ✓ done, ● working, nothing for idle.
func Glyph(s Status, reason string) string {
	switch s {
	case NeedsYou:
		switch reason {
		case ReasonApproval:
			return "!"
		case ReasonQuestion:
			return "?"
		}
		return "✗"
	case Done:
		return "✓"
	case Working:
		return "●"
	}
	return ""
}

// Icon is the glyph coloured with tmux style markup, for window names and
// the status bar.
func Icon(s Status, reason string) string {
	g := Glyph(s, reason)
	if g == "" {
		return ""
	}
	colour := map[Status]string{NeedsYou: "red", Done: "green", Working: "yellow"}[s]
	return "#[fg=" + colour + ",bold]" + g + "#[default]"
}

// Register records a pane, or updates where it is.
func Register(st *sqlite.Store, p Pane) error {
	_, err := st.DB.Exec(`
		INSERT INTO panes (id, task_id, tmux_pane, window) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
		  tmux_pane = COALESCE(NULLIF(excluded.tmux_pane, ''), tmux_pane),
		  window    = COALESCE(NULLIF(excluded.window, ''), window)`,
		p.ID, p.SessionID, p.TmuxPane, p.Window)
	return err
}

// Set applies a status report. It writes only when the status or reason
// changed, and reports whether it did.
func Set(st *sqlite.Store, c Change) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	var cur, reason, since sql.NullString
	err = tx.QueryRow(`SELECT status, reason, status_since FROM panes WHERE id = ?`, c.PaneID).Scan(&cur, &reason, &since)
	if c.Expect != nil && !c.Expect.matches(Status(cur.String), since.String) {
		return false, nil // changed since it was read
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if c.SessionID == "" {
			return false, fmt.Errorf("pane %s isn't registered", c.PaneID)
		}
		if _, err := tx.Exec(`INSERT INTO panes (id, task_id, tmux_pane, window) VALUES (?, ?, ?, ?)`,
			c.PaneID, c.SessionID, nullIfEmpty(c.TmuxPane), nullIfEmpty(c.Window)); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	}

	if c.TmuxPane != "" || c.Window != "" {
		if _, err := tx.Exec(`UPDATE panes SET
			tmux_pane = COALESCE(?, tmux_pane), window = COALESCE(?, window) WHERE id = ?`,
			nullIfEmpty(c.TmuxPane), nullIfEmpty(c.Window), c.PaneID); err != nil {
			return false, err
		}
	}

	from := Status(cur.String)
	if from == c.Status && reason.String == c.Reason {
		return false, tx.Commit()
	}

	now := sqlite.Now()
	seen := c.Status != Done
	if _, err := tx.Exec(`UPDATE panes SET status = ?, reason = ?, status_since = ?, seen = ?,
		agent = COALESCE(?, agent) WHERE id = ?`,
		nullIfEmpty(string(c.Status)), nullIfEmpty(c.Reason), now, seen, nullIfEmpty(c.Agent), c.PaneID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO status_events (pane_id, at, from_status, to_status, reason, source, task)
		VALUES (?, ?, ?, ?, ?, ?, (SELECT t.tmux_name FROM panes p JOIN tasks t ON t.id = p.task_id WHERE p.id = ?))`,
		c.PaneID, now, nullIfEmpty(string(from)), nullIfEmpty(string(c.Status)), nullIfEmpty(c.Reason), c.Source, c.PaneID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Seen marks a done pane idle once you've looked at it. needs you stays:
// only answering clears it.
func Seen(st *sqlite.Store, paneID string) (bool, error) {
	p, err := Get(st, paneID)
	if err != nil || p == nil || p.Status != Done {
		return false, err
	}
	return Set(st, Change{PaneID: paneID, Status: Idle, Source: SourceFocus,
		Expect: &Expect{Status: Done, Since: p.StatusSince}})
}

// Get reads a pane, or nil when it isn't registered.
func Get(st *sqlite.Store, paneID string) (*Pane, error) {
	ps, err := query(st, `WHERE id = ?`, paneID)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

// ByTmuxPane finds the live pane with tmux id %N, or nil.
func ByTmuxPane(st *sqlite.Store, tmuxPane string) (*Pane, error) {
	ps, err := query(st, `WHERE tmux_pane = ?`, tmuxPane)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

// Live lists the panes that have a status.
func Live(st *sqlite.Store) ([]*Pane, error) {
	return query(st, `WHERE status IS NOT NULL`)
}

// Placed lists the panes recorded at a tmux %N, with a status or not.
func Placed(st *sqlite.Store) ([]*Pane, error) {
	return query(st, `WHERE tmux_pane IS NOT NULL`)
}

// SessionPanes lists a session's panes.
func SessionPanes(st *sqlite.Store, sessionID string) ([]*Pane, error) {
	return query(st, `WHERE task_id = ?`, sessionID)
}

// Detach forgets a pane's tmux place (it's gone) and clears its status.
func Detach(st *sqlite.Store, paneID, source string) error {
	if _, err := Set(st, Change{PaneID: paneID, Status: None, Source: source}); err != nil {
		return err
	}
	_, err := st.DB.Exec(`UPDATE panes SET tmux_pane = NULL WHERE id = ?`, paneID)
	return err
}

func query(st *sqlite.Store, where string, args ...any) ([]*Pane, error) {
	rows, err := st.DB.Query(`SELECT id, task_id, COALESCE(tmux_pane, ''), COALESCE(window, ''),
		COALESCE(agent, ''), COALESCE(status, ''), COALESCE(reason, ''), COALESCE(status_since, ''), seen
		FROM panes `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pane
	for rows.Next() {
		var p Pane
		var since string
		if err := rows.Scan(&p.ID, &p.SessionID, &p.TmuxPane, &p.Window, &p.Agent, &p.Status, &p.Reason, &since, &p.Seen); err != nil {
			return nil, err
		}
		p.StatusSince, _ = time.Parse(time.RFC3339Nano, since)
		out = append(out, &p)
	}
	return out, rows.Err()
}

// WindowIcon is the icon of a window's most urgent pane.
func WindowIcon(st *sqlite.Store, window string) (string, error) {
	ps, err := query(st, `WHERE window = ? AND tmux_pane IS NOT NULL`, window)
	if err != nil {
		return "", err
	}
	best := &Pane{}
	for _, p := range ps {
		if rank(p.Status) < rank(best.Status) {
			best = p
		}
	}
	return Icon(best.Status, best.Reason), nil
}

// Entry is a session in the queue.
type Entry struct {
	Session  string // tmux session name
	Status   Status // needs you or done
	Reason   string // of the pane waiting longest
	Since    time.Time
	Count    int    // panes in that status
	TmuxPane string // the pane waiting longest
}

// Queue lists the sessions waiting on you: needs you first, then done,
// each oldest first.
func Queue(st *sqlite.Store) ([]Entry, error) {
	rows, err := st.DB.Query(`SELECT s.tmux_name, p.status, COALESCE(p.reason, ''), p.status_since, p.tmux_pane
		FROM panes p JOIN tasks s ON s.id = p.task_id
		WHERE p.status IN ('needs_you', 'done') AND p.tmux_pane IS NOT NULL
		ORDER BY p.status_since`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bySession := map[string]*Entry{}
	var order []string
	for rows.Next() {
		var e Entry
		var since string
		if err := rows.Scan(&e.Session, &e.Status, &e.Reason, &since, &e.TmuxPane); err != nil {
			return nil, err
		}
		e.Since, _ = time.Parse(time.RFC3339Nano, since)
		e.Count = 1
		cur, ok := bySession[e.Session]
		switch {
		case !ok:
			bySession[e.Session] = &e
			order = append(order, e.Session)
		case rank(e.Status) < rank(cur.Status):
			*cur = e
		case e.Status == cur.Status:
			cur.Count++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(order))
	for _, s := range order {
		out = append(out, *bySession[s])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if rank(out[i].Status) != rank(out[j].Status) {
			return rank(out[i].Status) < rank(out[j].Status)
		}
		return out[i].Since.Before(out[j].Since)
	})
	return out, nil
}

// Events lists a pane's most recent status events, newest first.
func Events(st *sqlite.Store, paneID string, limit int) ([]Event, error) {
	rows, err := st.DB.Query(`SELECT pane_id, at, COALESCE(from_status, ''), COALESCE(to_status, ''),
		COALESCE(reason, ''), source FROM status_events WHERE pane_id = ? ORDER BY id DESC LIMIT ?`, paneID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at string
		if err := rows.Scan(&e.PaneID, &at, &e.From, &e.To, &e.Reason, &e.Source); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// LastUsed is when a pane's agent last reported through a hook or you last
// looked at the pane, from the events of the last Retention; zero when
// neither happened. Unlike status_since it isn't moved by the check, which
// clears every pane's status when tmux dies.
func LastUsed(st *sqlite.Store, paneID string) time.Time {
	var at sql.NullString
	if err := st.DB.QueryRow(`SELECT MAX(at) FROM status_events WHERE pane_id = ? AND source IN (?, ?)`,
		paneID, SourceHook, SourceFocus).Scan(&at); err != nil {
		return time.Time{} // unreadable counts as never used
	}
	t, _ := time.Parse(time.RFC3339Nano, at.String)
	return t
}

// PruneEvents deletes events older than Retention.
func PruneEvents(st *sqlite.Store, now time.Time) error {
	_, err := st.DB.Exec(`DELETE FROM status_events WHERE at < ?`, sqlite.Stamp(now.Add(-Retention)))
	return err
}

// Describe is a status in words, for wisp explain and the picker.
func Describe(s Status, reason string) string {
	switch s {
	case None:
		return "no status"
	case NeedsYou:
		if reason != "" {
			return "needs you (" + reason + ")"
		}
		return "needs you"
	}
	return strings.ReplaceAll(string(s), "_", " ")
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// AgentInfo is what wisp knows of the agent in a pane, for the picker and
// for restore.
type AgentInfo struct {
	SessionID      string
	TranscriptPath string
	Title          string
	Recap          string
	RecapAt        time.Time
	LastPrompt     string
	LastReply      string
}

// SaveAgent stores what's given; empty fields keep their old values.
func SaveAgent(st *sqlite.Store, paneID string, a AgentInfo) error {
	var recapAt any
	if !a.RecapAt.IsZero() {
		recapAt = sqlite.Stamp(a.RecapAt)
	}
	_, err := st.DB.Exec(`UPDATE panes SET
		agent_session_id = COALESCE(?, agent_session_id),
		transcript_path  = COALESCE(?, transcript_path),
		title            = COALESCE(?, title),
		recap            = COALESCE(?, recap),
		recap_at         = COALESCE(?, recap_at),
		last_prompt      = COALESCE(?, last_prompt),
		last_reply       = COALESCE(?, last_reply)
		WHERE id = ?`,
		nullIfEmpty(a.SessionID), nullIfEmpty(a.TranscriptPath), nullIfEmpty(a.Title), nullIfEmpty(a.Recap),
		recapAt, nullIfEmpty(a.LastPrompt), nullIfEmpty(a.LastReply), paneID)
	return err
}

// NewConversation records the conversation a pane's agent is in when it
// starts one (a new agent, /clear or /resume), or when the 5-second check
// finds it in another. When it's another conversation than the one known,
// that one's transcript, title, recap and exchange go with it; resuming
// the same conversation keeps them.
func NewConversation(st *sqlite.Store, paneID string, a AgentInfo) error {
	if _, err := st.DB.Exec(`UPDATE panes SET transcript_path = NULL, title = NULL, recap = NULL,
		recap_at = NULL, last_prompt = NULL, last_reply = NULL, title_pending = NULL, title_set = NULL,
		title_goal = NULL
		WHERE id = ? AND ? != '' AND COALESCE(agent_session_id, '') != ?`, paneID, a.SessionID, a.SessionID); err != nil {
		return err
	}
	return SaveAgent(st, paneID, a)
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

// GetAgent reads what wisp knows of a pane's agent.
func GetAgent(st *sqlite.Store, paneID string) (AgentInfo, error) {
	var a AgentInfo
	var recapAt string
	err := st.DB.QueryRow(`SELECT COALESCE(agent_session_id, ''), COALESCE(transcript_path, ''),
		COALESCE(title, ''), COALESCE(recap, ''), COALESCE(recap_at, ''), COALESCE(last_prompt, ''),
		COALESCE(last_reply, '') FROM panes WHERE id = ?`, paneID).
		Scan(&a.SessionID, &a.TranscriptPath, &a.Title, &a.Recap, &recapAt, &a.LastPrompt, &a.LastReply)
	if recapAt != "" {
		a.RecapAt, _ = time.Parse(time.RFC3339Nano, recapAt)
	}
	return a, err
}

// AgentPane is a live pane with a status and what wisp knows of its agent.
type AgentPane struct {
	Pane
	Info AgentInfo
}

// Agents lists every live pane that has a status, with its agent's details.
func Agents(st *sqlite.Store) ([]AgentPane, error) {
	rows, err := st.DB.Query(`SELECT id, task_id, tmux_pane, COALESCE(window, ''), COALESCE(agent, ''),
		status, COALESCE(reason, ''), COALESCE(status_since, ''), seen,
		COALESCE(agent_session_id, ''), COALESCE(transcript_path, ''), COALESCE(title, ''),
		COALESCE(recap, ''), COALESCE(recap_at, ''), COALESCE(last_prompt, ''), COALESCE(last_reply, '')
		FROM panes WHERE status IS NOT NULL AND tmux_pane IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentPane
	for rows.Next() {
		var a AgentPane
		var since, recapAt string
		if err := rows.Scan(&a.ID, &a.SessionID, &a.TmuxPane, &a.Window, &a.Agent, &a.Status, &a.Reason, &since, &a.Seen,
			&a.Info.SessionID, &a.Info.TranscriptPath, &a.Info.Title, &a.Info.Recap, &recapAt,
			&a.Info.LastPrompt, &a.Info.LastReply); err != nil {
			return nil, err
		}
		a.StatusSince, _ = time.Parse(time.RFC3339Nano, since)
		if recapAt != "" {
			a.Info.RecapAt, _ = time.Parse(time.RFC3339Nano, recapAt)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveTranscript stores what was read from a transcript at the end of a
// turn: the exchange and recap as they are now (an empty recap clears an
// out-of-date one), and the title when there is one.
func SaveTranscript(st *sqlite.Store, paneID string, a AgentInfo) error {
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

// Restore states of a resume record.
const (
	RestoreTried  = "tried"
	RestoreFailed = "failed"
	// RestoreDeclined marks a pane whose agent cleared its own resume
	// command (set-resume --clear); the pane has no command then.
	RestoreDeclined = "declined"
)

// Resume is a pane's resume command and its owner, the agent process.
type Resume struct {
	PaneID       string
	SessionID    string // the wisp session
	TmuxPane     string
	Command      []string
	Cwd          string
	OwnerPID     int
	OwnerStarted string // the owner's start time, so a reused pid isn't mistaken for it
	RestoreState string
}

// SetResume records a pane's resume command, which also clears any
// earlier restore attempt: the agent came back.
func SetResume(st *sqlite.Store, paneID string, r Resume) error {
	cmd, err := json.Marshal(r.Command)
	if err != nil {
		return err
	}
	_, err = st.DB.Exec(`UPDATE panes SET resume_command = ?, resume_cwd = ?, owner_pid = ?, owner_started = ?,
		restore_state = NULL WHERE id = ?`, string(cmd), nullIfEmpty(r.Cwd), r.OwnerPID, nullIfEmpty(r.OwnerStarted), paneID)
	return err
}

// HasResume reports whether a pane has a resume command recorded.
func HasResume(st *sqlite.Store, paneID string) bool {
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM panes WHERE id = ? AND resume_command IS NOT NULL`, paneID).Scan(&n); err != nil {
		return false // unreadable counts as none recorded
	}
	return n > 0
}

// SetResumeCwd keeps a recorded agent's directory current.
func SetResumeCwd(st *sqlite.Store, paneID, cwd string) error {
	_, err := st.DB.Exec(`UPDATE panes SET resume_cwd = ? WHERE id = ? AND resume_command IS NOT NULL`, cwd, paneID)
	return err
}

// ClearResume forgets a pane's resume command.
func ClearResume(st *sqlite.Store, paneID string) error {
	_, err := st.DB.Exec(`UPDATE panes SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL,
		owner_started = NULL, restore_state = NULL WHERE id = ?`, paneID)
	return err
}

// DeclineResume forgets a pane's resume command because its agent asked
// not to be resumed, and remembers that it asked, so the 5-second check
// doesn't record the same conversation again. The next resume command
// recorded (a new conversation's) replaces the mark.
func DeclineResume(st *sqlite.Store, paneID string) error {
	_, err := st.DB.Exec(`UPDATE panes SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL,
		owner_started = NULL, restore_state = ? WHERE id = ?`, RestoreDeclined, paneID)
	return err
}

// ResumeDeclined reports whether a pane's agent cleared its own resume
// command.
func ResumeDeclined(st *sqlite.Store, paneID string) bool {
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM panes WHERE id = ? AND resume_command IS NULL AND restore_state = ?`,
		paneID, RestoreDeclined).Scan(&n); err != nil {
		return false // unreadable counts as not declined
	}
	return n > 0
}

// MarkRestore records a restore attempt on a pane's resume command. The
// agent that recorded it is gone, so its owner is dropped too: the agent
// being started records itself on SessionStart.
func MarkRestore(st *sqlite.Store, paneID, state string) error {
	_, err := st.DB.Exec(`UPDATE panes SET restore_state = ?, owner_pid = NULL, owner_started = NULL WHERE id = ?`, state, paneID)
	return err
}

// GetResume reads a pane's resume record; Command is nil when it has none.
func GetResume(st *sqlite.Store, paneID string) (Resume, error) {
	rs, err := resumes(st, `WHERE id = ?`, paneID)
	if err != nil || len(rs) == 0 {
		return Resume{PaneID: paneID}, err
	}
	return rs[0], nil
}

// Recorded lists the live panes with a resume command.
func Recorded(st *sqlite.Store) ([]Resume, error) {
	return resumes(st, `WHERE resume_command IS NOT NULL AND tmux_pane IS NOT NULL`)
}

// SessionResumes lists a session's panes with a resume command.
func SessionResumes(st *sqlite.Store, sessionID string) ([]Resume, error) {
	return resumes(st, `WHERE resume_command IS NOT NULL AND task_id = ?`, sessionID)
}

func resumes(st *sqlite.Store, where string, args ...any) ([]Resume, error) {
	rows, err := st.DB.Query(`SELECT id, task_id, COALESCE(tmux_pane, ''), resume_command, COALESCE(resume_cwd, ''),
		COALESCE(owner_pid, 0), COALESCE(owner_started, ''), COALESCE(restore_state, '') FROM panes `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Resume
	for rows.Next() {
		var r Resume
		var cmd sql.NullString
		if err := rows.Scan(&r.PaneID, &r.SessionID, &r.TmuxPane, &cmd, &r.Cwd, &r.OwnerPID, &r.OwnerStarted, &r.RestoreState); err != nil {
			return nil, err
		}
		if cmd.Valid {
			if err := json.Unmarshal([]byte(cmd.String), &r.Command); err != nil {
				r.Command = nil // an unreadable command is no command
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
