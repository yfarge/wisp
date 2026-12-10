package agent

import (
	"database/sql"
	"encoding/json"
	"time"

	"wisp/gateway/sqlite"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Info is what wisp knows of the agent in a pane, for the picker and
// for restore.
type Info struct {
	SessionID      string
	TranscriptPath string
	Title          string
	Recap          string
	RecapAt        time.Time
	LastPrompt     string
	LastReply      string
}

// Save stores what's given; empty fields keep their old values.
func Save(st *sqlite.Store, paneID string, a Info) error {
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

// Get reads what wisp knows of a pane's agent.
func Get(st *sqlite.Store, paneID string) (Info, error) {
	var a Info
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

// Listed is a live pane with a status and what wisp knows of its agent.
type Listed struct {
	ID          string // the pane's id
	SessionID   string // the wisp session
	TmuxPane    string
	Window      string
	Agent       string
	Status      string // the pane's status, kept by domain-status
	Reason      string
	StatusSince time.Time
	Seen        bool
	Info        Info
}

// List lists every live pane that has a status, with its agent's details.
func List(st *sqlite.Store) ([]Listed, error) {
	rows, err := st.DB.Query(`SELECT id, task_id, tmux_pane, COALESCE(window, ''), COALESCE(agent, ''),
		status, COALESCE(reason, ''), COALESCE(status_since, ''), seen,
		COALESCE(agent_session_id, ''), COALESCE(transcript_path, ''), COALESCE(title, ''),
		COALESCE(recap, ''), COALESCE(recap_at, ''), COALESCE(last_prompt, ''), COALESCE(last_reply, '')
		FROM panes WHERE status IS NOT NULL AND tmux_pane IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Listed
	for rows.Next() {
		var a Listed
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

// MoveResumeDirs moves the resume folder of each of a session's agents
// that has one, in the caller's transaction: move gives a pane's folder its
// new place.
func MoveResumeDirs(tx sqlite.Tx, sessionID string, move func(cwd string, paneID string) string) error {
	rows, err := tx.Query("SELECT id, resume_cwd FROM panes WHERE task_id = ? AND resume_cwd IS NOT NULL", sessionID)
	if err != nil {
		return err
	}
	cwds := map[string]string{}
	for rows.Next() {
		var id, cwd string
		if err := rows.Scan(&id, &cwd); err != nil {
			rows.Close()
			return err
		}
		cwds[id] = cwd
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for id, cwd := range cwds {
		if _, err := tx.Exec("UPDATE panes SET resume_cwd = ? WHERE id = ?", move(cwd, id), id); err != nil {
			return err
		}
	}
	return nil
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
