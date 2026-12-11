package status

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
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
	Agent       string // the pane's agent's harness, or "setup" for a setup window
	Status      Status
	Reason      string
	StatusSince time.Time
	Seen        bool
	SetupRunID  int64 // for a setup window: the run whose status it shows
}

// Change is a status report for one pane. SessionID, TmuxPane and Window
// register the pane if it's new and keep its place current.
type Change struct {
	PaneID    string
	SessionID string
	TmuxPane  string
	Window    string
	Agent     string // the harness reporting; the pane's agent is kept by domain-agent
	Status    Status
	Reason    string
	Source    string
	// SetupRunID, when set, makes the status the setup run's: a setup
	// window has no agent. Otherwise the status is the pane's open agent's.
	SetupRunID int64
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

// matches reports whether a stored status and its since are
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

// Set applies a status report. It writes only when the status or reason
// changed, and reports whether it did. The status is the setup run's when
// the change names one, otherwise the pane's open agent's; a pane with
// neither has no one to hold a status, and Set fails.
func Set(st *sqlite.Store, c Change) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	// The store begins every transaction immediate, holding the write lock,
	// so a pane.Register from another process can't add the pane between
	// this read and the Insert below.
	var known int
	err = tx.QueryRow(`SELECT 1 FROM pane WHERE id = ?`, c.PaneID).Scan(&known)
	registered := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	o := owner{runID: c.SetupRunID}
	if o.runID == 0 {
		id, open, err := agent.CurrentIn(tx, pane.ID(c.PaneID))
		if err != nil {
			return false, err
		}
		if !open {
			return false, fmt.Errorf("pane %s has no agent to hold its status", c.PaneID)
		}
		o.agentID = string(id) // TODO(Task 58): status holds an agent.ID
	}

	var cur, reason, since sql.NullString
	err = tx.QueryRow(`SELECT status, reason, since FROM status WHERE `+o.where(), o.key()).Scan(&cur, &reason, &since)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if c.Expect != nil && !c.Expect.matches(Status(cur.String), since.String) {
		return false, nil // changed since it was read
	}

	if !registered {
		if c.SessionID == "" {
			return false, fmt.Errorf("pane %s isn't registered", c.PaneID)
		}
		if err := pane.Insert(tx, pane.Pane{ID: pane.ID(c.PaneID), SessionID: qid.Qid(c.SessionID), TmuxPane: c.TmuxPane, Window: c.Window}); err != nil {
			return false, err
		}
	}
	if c.TmuxPane != "" || c.Window != "" {
		if err := pane.Place(tx, pane.ID(c.PaneID), c.TmuxPane, c.Window); err != nil {
			return false, err
		}
	}

	from := Status(cur.String)
	if from == c.Status && reason.String == c.Reason {
		return false, tx.Commit()
	}

	now := sqlite.Now()
	switch {
	case c.Status == None:
		_, err = tx.Exec(`DELETE FROM status WHERE `+o.where(), o.key())
	case cur.Valid:
		_, err = tx.Exec(`UPDATE status SET status = ?, reason = ?, since = ?, seen = ? WHERE `+o.where(),
			string(c.Status), nullIfEmpty(c.Reason), now, c.Status != Done, o.key())
	default:
		_, err = tx.Exec(`INSERT INTO status (agent_id, setup_run_id, status, reason, since, seen) VALUES (?, ?, ?, ?, ?, ?)`,
			nullIfEmpty(o.agentID), o.run(), string(c.Status), nullIfEmpty(c.Reason), now, c.Status != Done)
	}
	if err != nil {
		return false, err
	}
	// The event names the pane's session by its tmux name, read from
	// session's table, which domain-session owns, until the composer reads
	// across owners in stage 5.
	if _, err := tx.Exec(`INSERT INTO status_history (agent_id, setup_run_id, pane_id, task, at, from_status, to_status, reason, origin)
		VALUES (?, ?, ?, (SELECT s.tmux_name FROM pane p JOIN session s ON s.id = p.session_id WHERE p.id = ?), ?, ?, ?, ?, ?)`,
		nullIfEmpty(o.agentID), o.run(), c.PaneID, c.PaneID, now,
		nullIfEmpty(string(from)), nullIfEmpty(string(c.Status)), nullIfEmpty(c.Reason), c.Source); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// owner is whose status a change is: an agent's or a setup run's.
type owner struct {
	agentID string
	runID   int64
}

func (o owner) where() string {
	if o.runID != 0 {
		return `setup_run_id = ?`
	}
	return `agent_id = ?`
}

func (o owner) key() any {
	if o.runID != 0 {
		return o.runID
	}
	return o.agentID
}

// run is the setup run's id, or NULL for an agent's status.
func (o owner) run() any {
	if o.runID == 0 {
		return nil
	}
	return o.runID
}

// Seen marks a done pane idle once you've looked at it. needs you stays:
// only answering clears it.
func Seen(st *sqlite.Store, paneID string) (bool, error) {
	p, err := Get(st, paneID)
	if err != nil || p == nil || p.Status != Done {
		return false, err
	}
	return Set(st, Change{PaneID: paneID, Status: Idle, Source: SourceFocus, SetupRunID: p.SetupRunID,
		Expect: &Expect{Status: Done, Since: p.StatusSince}})
}

// Get reads a pane, or nil when it isn't registered.
func Get(st *sqlite.Store, paneID string) (*Pane, error) {
	ps, err := query(st, `WHERE p.id = ?`, paneID)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

// ByTmuxPane finds the live pane with tmux id %N, or nil.
func ByTmuxPane(st *sqlite.Store, tmuxPane string) (*Pane, error) {
	ps, err := query(st, `WHERE p.tmux_pane = ?`, tmuxPane)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

// Live lists the panes that have a status.
func Live(st *sqlite.Store) ([]*Pane, error) {
	return query(st, `WHERE ps.status IS NOT NULL`)
}

// Placed lists the panes recorded at a tmux %N, with a status or not.
func Placed(st *sqlite.Store) ([]*Pane, error) {
	return query(st, `WHERE p.tmux_pane IS NOT NULL`)
}

// SessionPanes lists a session's panes.
func SessionPanes(st *sqlite.Store, sessionID string) ([]*Pane, error) {
	return query(st, `WHERE p.session_id = ?`, sessionID)
}

// Detach forgets a pane's tmux place (it's gone) and clears its status.
func Detach(st *sqlite.Store, paneID, source string) error {
	p, err := Get(st, paneID)
	if err != nil {
		return err
	}
	if p != nil && p.Status != None {
		if _, err := Set(st, Change{PaneID: paneID, Status: None, Source: source, SetupRunID: p.SetupRunID}); err != nil {
			return err
		}
	}
	return pane.Forget(st, pane.ID(paneID))
}

// paneStatus is SQL, two common table expressions, for the status each
// pane shows. setup_pane is each setup window's pane and its latest setup
// run, the newest run recorded in the pane. pane_status is a pane's status:
// its open agent's, or for a pane with no open agent, its latest setup
// run's. status reads agent's and setup_run's tables by joins for it until
// the composer reads across owners in stage 5. The setup_pane rule is also
// written in domain-agent's List (domain-agent/agent/records.go): change
// both together.
const paneStatus = `setup_pane AS (
		SELECT pane_id, MAX(id) AS run_id FROM setup_run
		WHERE pane_id IS NOT NULL GROUP BY pane_id),
	pane_status AS (
		SELECT a.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
		FROM status s JOIN agent a ON a.id = s.agent_id
		WHERE a.ended_at IS NULL
		UNION ALL
		SELECT sp.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
		FROM setup_pane sp JOIN status s ON s.setup_run_id = sp.run_id
		WHERE NOT EXISTS (SELECT 1 FROM agent a WHERE a.pane_id = sp.pane_id AND a.ended_at IS NULL))`

// query reads panes (p) and their statuses (ps). A pane's Agent is its
// agent's harness: the open agent's, else the one that left the pane last.
// A setup window has no agent; its setup runs name it.
func query(st *sqlite.Store, where string, args ...any) ([]*Pane, error) {
	rows, err := st.DB.Query(`WITH `+paneStatus+`
		SELECT p.id, COALESCE(p.session_id, ''), COALESCE(p.tmux_pane, ''), COALESCE(p.window, ''),
			COALESCE(
				(SELECT harness FROM agent WHERE id = `+agent.LatestOf("p.id")+`),
				CASE WHEN sp.pane_id IS NOT NULL THEN 'setup' END,
				''),
			COALESCE(ps.status, ''), COALESCE(ps.reason, ''), COALESCE(ps.since, ''), COALESCE(ps.seen, 1),
			COALESCE(ps.setup_run_id, 0)
		FROM pane p
		LEFT JOIN pane_status ps ON ps.pane_id = p.id
		LEFT JOIN setup_pane sp ON sp.pane_id = p.id `+where+`
		ORDER BY p.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pane
	for rows.Next() {
		var p Pane
		var since string
		if err := rows.Scan(&p.ID, &p.SessionID, &p.TmuxPane, &p.Window, &p.Agent, &p.Status, &p.Reason, &since, &p.Seen, &p.SetupRunID); err != nil {
			return nil, err
		}
		p.StatusSince, _ = time.Parse(time.RFC3339Nano, since)
		out = append(out, &p)
	}
	return out, rows.Err()
}

// WindowIcon is the icon of a window's most urgent pane.
func WindowIcon(st *sqlite.Store, window string) (string, error) {
	ps, err := query(st, `WHERE p.window = ? AND p.tmux_pane IS NOT NULL`, window)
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
// each oldest first. It reads each pane's session's tmux name from
// session's table, which domain-session owns, until the composer reads
// across owners in stage 5.
func Queue(st *sqlite.Store) ([]Entry, error) {
	rows, err := st.DB.Query(`WITH ` + paneStatus + `
		SELECT s.tmux_name, ps.status, COALESCE(ps.reason, ''), ps.since, p.tmux_pane
		FROM pane_status ps JOIN pane p ON p.id = ps.pane_id JOIN session s ON s.id = p.session_id
		WHERE ps.status IN ('needs_you', 'done') AND p.tmux_pane IS NOT NULL
		ORDER BY ps.since`)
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

// Events lists the most recent changes of a pane's status, newest first:
// the history of its agent (the open one, else the one that left it last),
// which a fresh start in the pane begins anew. A setup window shows its
// latest setup run's rows in it, and a pane with neither the rows recorded
// in it. A run's rows are also matched by pane: a run's id is freed when
// its worktree is removed, and the history of the run that had it stays.
func Events(st *sqlite.Store, paneID string, limit int) ([]Event, error) {
	key, args := `pane_id = ?`, []any{paneID}
	var agentID sql.NullString
	if err := st.DB.QueryRow(`SELECT `+agent.LatestOf("?"), paneID).Scan(&agentID); err != nil {
		return nil, err
	}
	if agentID.Valid {
		key, args = `agent_id = ?`, []any{agentID.String}
	} else {
		// status reads setup_run's table, which domain-setup owns, until
		// the composer reads across owners in stage 5.
		var run int64
		err := st.DB.QueryRow(`SELECT id FROM setup_run WHERE pane_id = ? ORDER BY id DESC LIMIT 1`, paneID).Scan(&run)
		switch {
		case err == nil:
			key, args = `setup_run_id = ? AND pane_id = ?`, []any{run, paneID}
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	}
	rows, err := st.DB.Query(`SELECT COALESCE(pane_id, ''), at, COALESCE(from_status, ''), COALESCE(to_status, ''),
		COALESCE(reason, ''), origin FROM status_history WHERE `+key+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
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
// looked at the pane, from the history of the last Retention; zero when
// neither happened. Unlike a status's since it isn't moved by the check,
// which clears every pane's status when tmux dies.
func LastUsed(st *sqlite.Store, paneID string) time.Time {
	var at sql.NullString
	if err := st.DB.QueryRow(`SELECT MAX(at) FROM status_history WHERE pane_id = ? AND origin IN (?, ?)`,
		paneID, SourceHook, SourceFocus).Scan(&at); err != nil {
		return time.Time{} // unreadable counts as never used
	}
	t, _ := time.Parse(time.RFC3339Nano, at.String)
	return t
}

// ClearEarlierRuns deletes the statuses of the setup runs of runID's
// worktree that came before it. A new run starts with no status, and a
// failed run's needs you, hidden behind it, would otherwise stay. It reads
// setup_run's table, which domain-setup owns, until the composer reads
// across owners in stage 5.
func ClearEarlierRuns(st *sqlite.Store, runID int64) error {
	_, err := st.DB.Exec(`DELETE FROM status WHERE setup_run_id IN (
		SELECT id FROM setup_run
		WHERE worktree_id = (SELECT worktree_id FROM setup_run WHERE id = ?) AND id < ?)`, runID, runID)
	return err
}

// PruneEvents deletes status history older than Retention.
func PruneEvents(st *sqlite.Store, now time.Time) error {
	_, err := st.DB.Exec(`DELETE FROM status_history WHERE at < ?`, sqlite.Stamp(now.Add(-Retention)))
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
