package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Sources of an agent's start: Claude's SessionStart sources, and wisp's
// own restore.
const (
	SourceStartup = "startup"
	SourceResume  = "resume"
	SourceClear   = "clear"
	SourceCompact = "compact"
	SourceRestore = "restore"
	// SourceHook is wisp's own: a hook or a harness reporting by hand
	// named the pane's harness. It keeps the pane's open agent.
	SourceHook = "hook"
	// SourceCheck is wisp's own: the 5-second check found the harness
	// running in the pane, in a conversation. It keeps the pane's open
	// agent; in a pane with none, it's a resume of that conversation.
	SourceCheck = "check"
)

// LatestOf is, as SQL, the id of the agent of the pane whose id is paneID
// (an SQL expression): its open agent, or when it has none (its task is
// stopped, or its harness quit), the agent that left the pane last. An
// agent reopened in a pane keeps its old started_at, so it's ordered by
// when it ended. Restore and the resume record work on it, so a stopped
// task's records are still found; status reads the pane's harness by it.
func LatestOf(paneID string) string {
	return `(SELECT id FROM agent WHERE pane_id = ` + paneID + `
		ORDER BY ended_at IS NULL DESC, ended_at DESC, started_at DESC, rowid DESC LIMIT 1)`
}

// Current returns the pane's open agent: the one whose ended_at is NULL.
func Current(st *sqlite.Store, paneID string) (id string, ok bool, err error) {
	return current(st.DB, paneID)
}

// CurrentIn is Current inside a transaction, for a write that depends on
// the pane's open agent.
func CurrentIn(q sqlite.Tx, paneID string) (id string, ok bool, err error) {
	return current(q, paneID)
}

func current(q sqlite.Tx, paneID string) (string, bool, error) {
	var id string
	err := q.QueryRow(`SELECT id FROM agent WHERE pane_id = ? AND ended_at IS NULL`, paneID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// Start records that a harness started, or started again, in a pane, and
// returns the pane's agent after it. It follows the design's rules for
// what counts as the same agent:
//   - /clear, compaction, a hook naming the harness, the 5-second check and
//     wisp's restore keep the pane's open agent.
//   - restore in a pane with no open agent reopens the pane's last agent:
//     its task was stopped, or its pane died.
//   - resuming a conversation whose agent has ended reopens that agent in
//     this pane, and so does the check finding the harness in it in a pane
//     with no open agent.
//   - resuming a conversation of the pane's own agent, or one wisp doesn't
//     know, keeps the pane's open agent. Claude reports a fork as a resume
//     of a conversation wisp doesn't know, so a fork keeps it too.
//   - a fresh start, resuming a conversation whose agent is open in another
//     pane, or any other start in a pane with no open agent, ends the
//     pane's open agent and starts a new one, in the pane's task.
func Start(st *sqlite.Store, paneID, taskID, harness, source, sessionID string) (string, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	cur, open, err := current(tx, paneID)
	if err != nil {
		return "", err
	}
	switch source {
	case SourceClear, SourceCompact, SourceHook:
		if open {
			return cur, nil
		}
	case SourceRestore:
		if open {
			return cur, nil
		}
		var last string
		err := tx.QueryRow(`SELECT id FROM agent WHERE id = `+LatestOf("?"), paneID).Scan(&last)
		switch {
		case err == nil:
			return last, reopen(tx, last, paneID, taskID)
		case !errors.Is(err, sql.ErrNoRows):
			return "", err
		}
	case SourceResume, SourceCheck:
		if source == SourceCheck && open {
			return cur, nil
		}
		owner, ended, found, err := conversationAgent(tx, sessionID)
		if err != nil {
			return "", err
		}
		switch {
		case found && ended:
			if open {
				if err := end(tx, cur); err != nil {
					return "", err
				}
			}
			return owner, reopen(tx, owner, paneID, taskID)
		case open && (!found || owner == cur):
			return cur, nil
		}
	}

	// Anything else is a fresh start: startup, a resume of a conversation
	// whose agent is open in another pane, and any start the rules above
	// don't keep or reopen an agent for.
	if open {
		if err := end(tx, cur); err != nil {
			return "", err
		}
	}
	now := time.Now()
	id := qid.NewOf[qid.Agent](now)
	if _, err := tx.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, id.DisplayID(), taskID, paneID, harness, sqlite.Stamp(now)); err != nil {
		return "", err
	}
	return string(id), tx.Commit()
}

// End ends the pane's open agent: its harness quit. Only an agent that
// started by startedBy ends, so one started since the quit was seen is
// left alone. Its resume record stays as it is. A pane with no open agent
// is left alone.
func End(st *sqlite.Store, paneID string, startedBy time.Time) error {
	_, err := st.DB.Exec(`UPDATE agent SET ended_at = ? WHERE pane_id = ? AND ended_at IS NULL AND started_at <= ?`,
		sqlite.Now(), paneID, sqlite.Stamp(startedBy))
	return err
}

// conversationAgent finds the agent that was last in the conversation
// sessionID, and whether it has ended. agent reads conversation's table
// here until the composer exists (stage 5): conversation sits above agent.
func conversationAgent(tx sqlite.Tx, sessionID string) (id string, ended, found bool, err error) {
	if sessionID == "" {
		return "", false, false, nil
	}
	err = tx.QueryRow(`SELECT a.id, a.ended_at IS NOT NULL FROM conversation c JOIN agent a ON a.id = c.agent_id
		WHERE c.session_id = ? ORDER BY c.started_at DESC, c.rowid DESC LIMIT 1`, sessionID).Scan(&id, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	return id, ended, err == nil, err
}

// end ends an agent now.
func end(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`UPDATE agent SET ended_at = ? WHERE id = ?`, sqlite.Now(), id)
	return err
}

// reopen makes an ended agent the open agent of a pane, in the pane's
// task, and commits.
func reopen(tx *sql.Tx, id, paneID, taskID string) error {
	if _, err := tx.Exec(`UPDATE agent SET pane_id = ?, task_id = ?, ended_at = NULL WHERE id = ?`, paneID, taskID, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Info is what wisp knows of the conversation a pane's agent is in, for the
// picker and for restore.
type Info struct {
	SessionID      string
	TranscriptPath string
	Title          string
	Recap          string
	RecapAt        time.Time
	LastPrompt     string
	LastReply      string
}

// Get reads the conversation the pane's agent is in, or was in last when
// its task is stopped; empty when there's none. agent reads conversation's
// table here until the composer exists (stage 5).
func Get(st *sqlite.Store, paneID string) (Info, error) {
	var a Info
	var recapAt string
	err := st.DB.QueryRow(`SELECT session_id, COALESCE(transcript_path, ''), COALESCE(name, ''), COALESCE(recap, ''),
		COALESCE(recap_at, ''), COALESCE(last_prompt, ''), COALESCE(last_reply, '')
		FROM conversation WHERE agent_id = `+LatestOf("?")+`
		ORDER BY started_at DESC, rowid DESC LIMIT 1`, paneID).
		Scan(&a.SessionID, &a.TranscriptPath, &a.Title, &a.Recap, &recapAt, &a.LastPrompt, &a.LastReply)
	if errors.Is(err, sql.ErrNoRows) {
		return Info{}, nil
	}
	if recapAt != "" {
		a.RecapAt, _ = time.Parse(time.RFC3339Nano, recapAt)
	}
	return a, err
}

// Listed is a live pane with a status and what wisp knows of its agent.
type Listed struct {
	ID          string // the pane's id
	SessionID   string // the pane's session
	TmuxPane    string
	Window      string
	Agent       string // the agent's harness
	Status      string // the pane's status, kept by domain-status
	Reason      string
	StatusSince time.Time
	Seen        bool
	Info        Info
}

// List lists every live pane that has a status, with its agent's harness
// and conversation. A pane's status is its open agent's, or for a setup
// window, which has no agent, its latest setup run's, the newest run
// recorded in the pane: the rule domain-status reads by. List reads pane,
// agent, conversation, status and setup_run across their owners until the
// composer replaces it in stage 5.
//
// The setup_pane rule below is also written in domain-status's paneStatus
// (domain-status/status/status.go): change both together.
func List(st *sqlite.Store) ([]Listed, error) {
	rows, err := st.DB.Query(`WITH setup_pane AS (
			SELECT pane_id, MAX(id) AS run_id FROM setup_run
			WHERE pane_id IS NOT NULL GROUP BY pane_id)
		SELECT p.id, COALESCE(p.session_id, ''), p.tmux_pane, COALESCE(p.window, ''), COALESCE(a.harness, ''),
		s.status, COALESCE(s.reason, ''), s.since, s.seen,
		COALESCE(c.session_id, ''), COALESCE(c.transcript_path, ''), COALESCE(c.name, ''),
		COALESCE(c.recap, ''), COALESCE(c.recap_at, ''), COALESCE(c.last_prompt, ''), COALESCE(c.last_reply, '')
		FROM pane p
		LEFT JOIN agent a ON a.id = ` + LatestOf("p.id") + `
		LEFT JOIN setup_pane sp ON sp.pane_id = p.id
		JOIN status s ON CASE WHEN a.id IS NOT NULL AND a.ended_at IS NULL THEN s.agent_id = a.id
			ELSE s.setup_run_id = sp.run_id END
		LEFT JOIN conversation c ON c.rowid = (SELECT rowid FROM conversation WHERE agent_id = a.id
			ORDER BY started_at DESC, rowid DESC LIMIT 1)
		WHERE p.tmux_pane IS NOT NULL
		ORDER BY p.rowid`)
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
	// RestoreDeclined marks an agent that cleared its own resume command
	// (set-resume --clear); it has no command then.
	RestoreDeclined = "declined"
)

// Resume is a pane's agent's resume command and its owner, the agent
// process.
type Resume struct {
	PaneID       string
	SessionID    string // the pane's session
	TmuxPane     string
	Command      []string
	Cwd          string
	OwnerPID     int
	OwnerStarted string // the owner's start time, so a reused pid isn't mistaken for it
	RestoreState string
}

// SetResume records the resume command of a pane's open agent, which also
// clears any earlier restore attempt: the agent came back.
func SetResume(st *sqlite.Store, paneID string, r Resume) error {
	cmd, err := json.Marshal(r.Command)
	if err != nil {
		return err
	}
	id, ok, err := Current(st, paneID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("pane %s has no agent to record a resume command for", paneID)
	}
	_, err = st.DB.Exec(`UPDATE agent SET resume_command = ?, resume_cwd = ?, owner_pid = ?, owner_started = ?,
		restore_state = NULL WHERE id = ?`, string(cmd), nullIfEmpty(r.Cwd), r.OwnerPID, nullIfEmpty(r.OwnerStarted), id)
	return err
}

// HasResume reports whether a pane's agent has a resume command recorded.
func HasResume(st *sqlite.Store, paneID string) bool {
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM agent WHERE id = `+LatestOf("?")+` AND resume_command IS NOT NULL`,
		paneID).Scan(&n); err != nil {
		return false // unreadable counts as none recorded
	}
	return n > 0
}

// SetResumeCwd keeps the directory of a pane's open agent current, when it
// has a resume command.
func SetResumeCwd(st *sqlite.Store, paneID, cwd string) error {
	_, err := st.DB.Exec(`UPDATE agent SET resume_cwd = ? WHERE pane_id = ? AND ended_at IS NULL
		AND resume_command IS NOT NULL`, cwd, paneID)
	return err
}

// MoveResumeDirs moves the resume folder of each of a session's agents
// that has one, in the caller's transaction: move gives a folder its new
// place, given the folder and the agent's pane.
func MoveResumeDirs(tx sqlite.Tx, sessionID string, move func(cwd string, paneID string) string) error {
	rows, err := tx.Query("SELECT id, COALESCE(pane_id, ''), resume_cwd FROM agent WHERE task_id = ? AND resume_cwd IS NOT NULL", sessionID)
	if err != nil {
		return err
	}
	type found struct{ paneID, cwd string }
	cwds := map[string]found{}
	for rows.Next() {
		var id string
		var f found
		if err := rows.Scan(&id, &f.paneID, &f.cwd); err != nil {
			rows.Close()
			return err
		}
		cwds[id] = f
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for id, f := range cwds {
		if _, err := tx.Exec("UPDATE agent SET resume_cwd = ? WHERE id = ?", move(f.cwd, f.paneID), id); err != nil {
			return err
		}
	}
	return nil
}

// ClearResume forgets a pane's agent's resume command.
func ClearResume(st *sqlite.Store, paneID string) error {
	_, err := st.DB.Exec(`UPDATE agent SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL,
		owner_started = NULL, restore_state = NULL WHERE id = `+LatestOf("?"), paneID)
	return err
}

// DeclineResume forgets a pane's agent's resume command because the agent
// asked not to be resumed, and remembers that it asked, so the 5-second
// check doesn't record the same conversation again. The next resume command
// recorded (a new conversation's) replaces the mark.
func DeclineResume(st *sqlite.Store, paneID string) error {
	_, err := st.DB.Exec(`UPDATE agent SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL,
		owner_started = NULL, restore_state = ? WHERE id = `+LatestOf("?"), RestoreDeclined, paneID)
	return err
}

// ResumeDeclined reports whether a pane's agent cleared its own resume
// command.
func ResumeDeclined(st *sqlite.Store, paneID string) bool {
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM agent WHERE id = `+LatestOf("?")+`
		AND resume_command IS NULL AND restore_state = ?`, paneID, RestoreDeclined).Scan(&n); err != nil {
		return false // unreadable counts as not declined
	}
	return n > 0
}

// MarkRestore records a restore attempt on a pane's agent's resume command.
// The process that recorded it is gone, so its owner is dropped too: the
// one being started records itself on SessionStart.
func MarkRestore(st *sqlite.Store, paneID, state string) error {
	_, err := st.DB.Exec(`UPDATE agent SET restore_state = ?, owner_pid = NULL, owner_started = NULL
		WHERE id = `+LatestOf("?"), state, paneID)
	return err
}

// GetResume reads a pane's agent's resume record; Command is nil when it
// has none.
func GetResume(st *sqlite.Store, paneID string) (Resume, error) {
	rs, err := resumes(st, `WHERE p.id = ?`, paneID)
	if err != nil || len(rs) == 0 {
		return Resume{PaneID: paneID}, err
	}
	return rs[0], nil
}

// Recorded lists the live panes whose agent has a resume command.
func Recorded(st *sqlite.Store) ([]Resume, error) {
	return resumes(st, `WHERE a.resume_command IS NOT NULL AND p.tmux_pane IS NOT NULL`)
}

// SessionResumes lists a session's panes whose agent has a resume command.
func SessionResumes(st *sqlite.Store, sessionID string) ([]Resume, error) {
	return resumes(st, `WHERE a.resume_command IS NOT NULL AND p.session_id = ?`, sessionID)
}

// resumes reads each pane's agent's resume record, one per pane. It reads
// pane's table for the pane's place and session until the composer exists
// (stage 5).
func resumes(st *sqlite.Store, where string, args ...any) ([]Resume, error) {
	rows, err := st.DB.Query(`SELECT p.id, COALESCE(p.session_id, ''), COALESCE(p.tmux_pane, ''), a.resume_command, COALESCE(a.resume_cwd, ''),
		COALESCE(a.owner_pid, 0), COALESCE(a.owner_started, ''), COALESCE(a.restore_state, '')
		FROM pane p LEFT JOIN agent a ON a.id = `+LatestOf("p.id")+` `+where, args...)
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
