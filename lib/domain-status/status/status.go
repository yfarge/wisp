package status

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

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

// Retention is how long status events are kept, seven days: wispd's
// history chore deletes older ones hourly (PruneEvents), and wisp explain
// shows what is left. It also bounds LastUsed (7b-5 F13): two panes
// recorded with one conversation, both idle for a week, both read as
// never used, and the first wins the conversation (agent.Dedupe).
const Retention = 7 * 24 * time.Hour

// Pane is a pane's row.
type Pane struct {
	ID          pane.ID // tmux @ws_pane
	SessionID   qid.Qid
	TmuxPane    string // %N while live
	Window      string // tmux window id, @N
	Agent       string // the pane's agent's harness, or "setup" for a setup window
	Status      Status
	Reason      string
	StatusSince time.Time
	Seen        bool
	SetupRunID  qid.Qid  // for a setup window: the run whose status it shows
	AgentID     agent.ID // its latest agent's; "" for a setup window
}

// Change is a status report for one pane. SessionID, TmuxPane and Window
// register the pane if it's new and keep its place current.
type Change struct {
	PaneID    pane.ID
	SessionID qid.Qid
	TmuxPane  string
	Window    string
	Agent     string // the harness reporting; the pane's agent is kept by domain-agent
	Status    Status
	Reason    string
	Source    string
	// SetupRunID, when set, makes the status the setup run's: a setup
	// window has no agent. Otherwise the status is the pane's open agent's.
	// It is domain-setup's run id, held as a plain qid.
	SetupRunID qid.Qid
	// Expect, when set, is the status the change was decided from. The
	// change applies only while the pane still has it: the 5-second check
	// and focus decide from a row read earlier, and a hook that wrote in
	// between wins.
	Expect *Expect
	// At is when the change happened, from the hook's envelope. Zero
	// means now: a local write, which always applies.
	At time.Time
	// Notify is whether the change asks for a note when it is to needs you
	// or done.
	Notify bool
	// By, when set, is who made the change, recorded as its event's
	// source; Set fills in the status's owner as its agent. Unset, Source
	// decides it.
	By *log.Source
}

// Changed is the type of the event Set records for each change, with a
// ChangedPayload. Its partition key is the agent's id, else the setup
// run's.
const Changed = "status.changed"

// ChangedPayload is a status.changed event's payload. AgentID or SetupRun
// is the status's owner, the other left out. From and To are "" for none.
type ChangedPayload struct {
	PaneID   pane.ID  `json:"pane_id"`
	AgentID  agent.ID `json:"agent_id,omitempty"`
	SetupRun qid.Qid  `json:"setup_run,omitempty"`
	// Deprecated: the integer id a setup run had before migration 23,
	// which rewrote every event that held one to SetupRun. Never written.
	SetupRunID int64  `json:"setup_run_id,omitempty"`
	From       Status `json:"from"`
	To         Status `json:"to"`
	Reason     string `json:"reason"`
	Source     string `json:"source"`
	Notify     bool   `json:"notify"`
}

func init() {
	log.Register(Changed, changedKey)
}

// changedKey is a status.changed event's partition key: its agent's id, else
// its setup run's.
func changedKey(payload json.RawMessage) string {
	var p ChangedPayload
	_ = json.Unmarshal(payload, &p) // Append wrote it, so it is an object
	if p.AgentID != "" {
		return string(p.AgentID)
	}
	return string(p.SetupRun)
}

// changedBy is who a change's event says wrote it: the agent for a hook's,
// you for focus, and wisp itself for the check's and setup's.
func changedBy(o owner, c Change) log.Source {
	if c.By != nil {
		src := *c.By
		if src.AgentID == "" {
			src.AgentID = string(o.agentID)
		}
		return src
	}
	src := log.Source{Pane: string(c.PaneID)}
	switch c.Source {
	case SourceHook:
		src.Kind, src.AgentID = actor.Agent, string(o.agentID)
	case SourceFocus:
		src.Kind = actor.User
	case SourceCheck, SourceSetup:
		src.Kind = actor.System
	}
	return src
}

// Expect is a pane's status as read before deciding a change.
type Expect struct {
	Status Status
	Since  time.Time // zero matches any time
}

// matches reports whether a stored status and its since are
// still the ones expected.
func (e Expect) matches(cur Status, since time.Time) bool {
	if cur != e.Status {
		return false
	}
	return e.Since.IsZero() || since.Equal(e.Since)
}

// Event is one status change.
type Event struct {
	PaneID pane.ID
	At     time.Time
	From   Status
	To     Status
	Reason string
	Source string
}

// Rank is a status's place in the urgency order: needs you 0, done 1,
// working 2, idle 3, none 4.
func Rank(s Status) int {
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

// Before reports whether a status that began at aSince comes before one
// that began at bSince: the more urgent first; for two of the same, the
// longest waiting first for needs you, the most recent first otherwise.
func Before(a Status, aSince time.Time, b Status, bSince time.Time) bool {
	if Rank(a) != Rank(b) {
		return Rank(a) < Rank(b)
	}
	if a == NeedsYou {
		return aSince.Before(bSince)
	}
	return aSince.After(bSince)
}

// MostUrgent rolls statuses up: needs you, then done, working, idle.
func MostUrgent(ss ...Status) Status {
	best := None
	for _, s := range ss {
		if Rank(s) < Rank(best) {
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
//
// The change's At is the status's since. A change older than the owner's
// last change writes nothing, not even the pane's place: a hook that
// arrives late never overwrites a newer status, nor brings back one a
// None change cleared. One of the same time applies, so two hooks in one
// millisecond keep their order of arrival. A change with no At is a local
// write, as of now, and always applies, even when the stored since is
// ahead of this machine's clock. Each change is recorded as a
// status_history row and a status.changed event, in the change's
// transaction.
func Set(st *sqlite.Store, c Change) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	// The store begins every transaction immediate, holding the write lock,
	// so a pane.Register from another process can't add the pane between
	// this read and the Insert in SetIn.
	changed, err := SetIn(tx, c)
	if err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// SetIn is Set inside the caller's transaction, which it doesn't commit.
func SetIn(tx *sql.Tx, c Change) (bool, error) {
	q := db.New(tx)
	_, err := q.PaneRegistered(background, string(c.PaneID))
	registered := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	o := owner{runID: c.SetupRunID}
	if o.runID == "" {
		id, open, err := agent.CurrentIn(tx, c.PaneID)
		if err != nil {
			return false, err
		}
		if !open {
			return false, fmt.Errorf("pane %s has no agent to hold its status", c.PaneID)
		}
		o.agentID = id
	}

	row, err := o.read(q)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	cur := fromStatusRow(row)
	if c.Expect != nil && !c.Expect.matches(cur.status, cur.since) {
		return false, nil // changed since it was read
	}
	at := c.At
	if at.IsZero() {
		at = time.Now()
	} else {
		late, err := o.changedAfter(q, c.PaneID, at, found, cur.since)
		if err != nil || late {
			return false, err // a newer change was made since this happened
		}
	}

	if !registered {
		if c.SessionID == "" {
			return false, fmt.Errorf("pane %s isn't registered", c.PaneID)
		}
		if err := pane.Insert(tx, pane.Pane{ID: c.PaneID, SessionID: c.SessionID, TmuxPane: c.TmuxPane, Window: c.Window}); err != nil {
			return false, err
		}
	}
	if c.TmuxPane != "" || c.Window != "" {
		if err := pane.Place(tx, c.PaneID, c.TmuxPane, c.Window); err != nil {
			return false, err
		}
	}

	from := cur.status
	if from == c.Status && cur.reason == c.Reason {
		return false, nil
	}

	next := record{owner: o, status: c.Status, reason: c.Reason, since: at, seen: c.Status != Done}
	switch {
	case c.Status == None:
		err = o.delete(q)
	case found:
		err = o.update(q, next)
	default:
		err = q.InsertStatus(background, insertParams(next))
	}
	if err != nil {
		return false, err
	}
	e := Event{PaneID: c.PaneID, At: at, From: from, To: c.Status, Reason: c.Reason, Source: c.Source}
	if err := q.InsertHistory(background, historyParams(o, e)); err != nil {
		return false, err
	}
	payload := ChangedPayload{PaneID: c.PaneID, AgentID: o.agentID, SetupRun: o.runID, From: from, To: c.Status,
		Reason: c.Reason, Source: c.Source, Notify: c.Notify}
	if _, err := log.Append(tx, Changed, payload, changedBy(o, c), at); err != nil {
		return false, err
	}
	return true, nil
}

// PaneChangedAfter reports whether a status in a pane changed after at,
// whoever held it: a pane whose agent moved to another pane keeps its
// history, so a late hook from it can tell it is late. The check's
// changes to none don't count (LastChangeOfPane); a hook's do.
func PaneChangedAfter(q sqlite.DBTX, paneID pane.ID, at time.Time) (bool, error) {
	last, err := db.New(q).LastChangeOfPane(background, sqlite.NullText(string(paneID)))
	return last != "" && sqlite.Stamp(at) < last, err
}

// changedAfter reports whether the owner's status changed after at: its
// stored since, or, with no status row, its last change in the history,
// which a None change leaves behind.
func (o owner) changedAfter(q *db.Queries, paneID pane.ID, at time.Time, found bool, since time.Time) (bool, error) {
	if found {
		return at.Before(since), nil
	}
	var last string
	var err error
	if o.runID != "" {
		last, err = q.LastChangeOfRun(background, db.LastChangeOfRunParams{SetupRunID: o.runColumn(), PaneID: sqlite.NullText(string(paneID))})
	} else {
		last, err = q.LastChangeOfAgent(background, o.agentColumn())
	}
	return last != "" && sqlite.Stamp(at) < last, err
}

// owner is whose status a change is: an agent's or a setup run's. Each
// read and write of a status has one query for each.
type owner struct {
	agentID agent.ID
	runID   qid.Qid
}

func (o owner) read(q *db.Queries) (db.Status, error) {
	if o.runID != "" {
		return q.RunStatus(background, o.runColumn())
	}
	return q.AgentStatus(background, sqlite.Value(string(o.agentID)))
}

func (o owner) update(q *db.Queries, r record) error {
	if o.runID != "" {
		return q.UpdateRunStatus(background, updateRunParams(r))
	}
	return q.UpdateAgentStatus(background, updateAgentParams(r))
}

func (o owner) delete(q *db.Queries) error {
	if o.runID != "" {
		return q.DeleteRunStatus(background, o.runColumn())
	}
	return q.DeleteAgentStatus(background, sqlite.Value(string(o.agentID)))
}

// Seen marks a done pane idle once you've looked at it. needs you stays:
// only answering clears it.
func Seen(st *sqlite.Store, paneID pane.ID) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	changed, err := SeenIn(tx, paneID, time.Time{})
	if err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// SeenIn is Seen in the caller's transaction, as of at, when you looked:
// a done newer than that stays. A zero at is now.
func SeenIn(tx *sql.Tx, paneID pane.ID, at time.Time) (bool, error) {
	p, err := GetIn(tx, paneID)
	if err != nil || p == nil || p.Status != Done {
		return false, err
	}
	return SetIn(tx, Change{PaneID: paneID, Status: Idle, Source: SourceFocus, SetupRunID: p.SetupRunID,
		Expect: &Expect{Status: Done, Since: p.StatusSince}, At: at})
}

// Get reads a pane, or nil when it isn't registered.
func Get(st *sqlite.Store, paneID pane.ID) (*Pane, error) {
	return GetIn(st.DB, paneID)
}

// GetIn is Get in the caller's transaction.
func GetIn(q sqlite.DBTX, paneID pane.ID) (*Pane, error) {
	row, err := db.New(q).PaneByID(background, string(paneID))
	return paneOrNil(db.PanesRow(row), err)
}

// ByTmuxPane finds the live pane with tmux id %N, or nil.
func ByTmuxPane(st *sqlite.Store, tmuxPane string) (*Pane, error) {
	row, err := db.New(st.DB).PaneByTmuxPane(background, sqlite.Value(tmuxPane))
	return paneOrNil(db.PanesRow(row), err)
}

// paneOrNil reads a pane's row, or gives nil when the query found none.
func paneOrNil(row db.PanesRow, err error) (*Pane, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fromPaneRow(row), nil
}

// Live lists the panes that have a status.
func Live(st *sqlite.Store) ([]*Pane, error) {
	return panes(st.DB, db.PanesParams{WithStatus: true})
}

// Placed lists the panes recorded at a tmux %N, with a status or not.
func Placed(st *sqlite.Store) ([]*Pane, error) {
	return panes(st.DB, db.PanesParams{Placed: true})
}

// Reporting lists the placed panes that have a status, in the order they
// were registered: Panes with both of its filters. It runs in the caller's
// transaction, so a read of several owners' tables sees one moment.
func Reporting(q sqlite.Tx) ([]*Pane, error) {
	return panes(q, db.PanesParams{WithStatus: true, Placed: true})
}

// SessionPanes lists a session's panes.
func SessionPanes(st *sqlite.Store, sessionID qid.Qid) ([]*Pane, error) {
	return panes(st.DB, db.PanesParams{SessionID: sqlite.Value(string(sessionID))})
}

// Detach forgets a pane's tmux place (it's gone) and clears its status.
func Detach(st *sqlite.Store, paneID pane.ID, source string) error {
	p, err := Get(st, paneID)
	if err != nil {
		return err
	}
	if p != nil && p.Status != None {
		if _, err := Set(st, Change{PaneID: paneID, Status: None, Source: source, SetupRunID: p.SetupRunID}); err != nil {
			return err
		}
	}
	return pane.Forget(st, paneID)
}

// panes reads the panes that pass f's filters, with their statuses, in the
// order they were registered. It reads pane, agent and setup_run rows by
// joins until stage 7: hooks read one pane at a time, and the status line
// isn't an Item.
func panes(q sqlite.DBTX, f db.PanesParams) ([]*Pane, error) {
	rows, err := db.New(q).Panes(background, f)
	if err != nil {
		return nil, err
	}
	var out []*Pane
	for _, r := range rows {
		out = append(out, fromPaneRow(r))
	}
	return out, nil
}

// WindowIcon is the icon of a window's most urgent pane.
func WindowIcon(st *sqlite.Store, window string) (string, error) {
	ps, err := panes(st.DB, db.PanesParams{Window: sqlite.Value(window), Placed: true})
	if err != nil {
		return "", err
	}
	best := &Pane{}
	for _, p := range ps {
		if Rank(p.Status) < Rank(best.Status) {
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
// session's table, which domain-session owns, until stage 7: the status line
// isn't an Item.
func Queue(st *sqlite.Store) ([]Entry, error) {
	rows, err := db.New(st.DB).Waiting(background)
	if err != nil {
		return nil, err
	}
	bySession := map[string]*Entry{}
	var order []string
	for _, r := range rows {
		e := fromWaitingRow(r)
		cur, ok := bySession[e.Session]
		switch {
		case !ok:
			bySession[e.Session] = &e
			order = append(order, e.Session)
		case Rank(e.Status) < Rank(cur.Status):
			*cur = e
		case e.Status == cur.Status:
			cur.Count++
		}
	}
	out := make([]Entry, 0, len(order))
	for _, s := range order {
		out = append(out, *bySession[s])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if Rank(out[i].Status) != Rank(out[j].Status) {
			return Rank(out[i].Status) < Rank(out[j].Status)
		}
		return out[i].Since.Before(out[j].Since)
	})
	return out, nil
}

// Line renders the queue for the status bar: each session's icon, with
// how many of its panes wait when more than one, and its name; at most
// five sessions, then how many more. "" when nothing waits.
func Line(q []Entry) string {
	if len(q) == 0 {
		return ""
	}
	var parts []string
	for i, e := range q {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("#[dim]+%d#[default]", len(q)-5))
			break
		}
		icon := Icon(e.Status, e.Reason)
		if e.Count > 1 {
			icon += fmt.Sprintf("#[fg=colour245]%d#[default]", e.Count)
		}
		parts = append(parts, icon+" "+e.Session)
	}
	return strings.Join(parts, "  ") + "  "
}

// Events lists the most recent changes of a pane's status, newest first:
// the history of its agent (the open one, else the one that left it last),
// which a fresh start in the pane begins anew. A setup window shows its
// latest setup run's rows in it, and a pane with neither the rows recorded
// in it. A run's rows are also matched by pane: before migration 23 a run's
// integer id was freed when its worktree was removed, and a later run could
// take it, so a run's qid may name rows of the run that had its id before.
//
// A setup window's latest run is the one with the highest seq, as the
// status it shows: setup_pane in queries.sql.
func Events(st *sqlite.Store, paneID pane.ID, limit int) ([]Event, error) {
	q := db.New(st.DB)
	rows, err := history(q, paneID, int64(limit))
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, r := range rows {
		out = append(out, fromHistoryRow(r))
	}
	return out, nil
}

// history reads a pane's history rows: its latest agent's, else its latest
// setup run's in it, else the rows recorded in it. It reads agent's and
// setup_run's tables until stage 7: explain, like hooks, reads one pane at a
// time.
func history(q *db.Queries, paneID pane.ID, limit int64) ([]db.StatusHistory, error) {
	agentID, err := q.LatestAgentOfPane(background, sqlite.Value(string(paneID)))
	switch {
	case err == nil:
		return q.HistoryOfAgent(background, db.HistoryOfAgentParams{AgentID: sqlite.Value(agentID), MaxRows: limit})
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	run, err := q.LatestRunOfPane(background, sqlite.Value(string(paneID)))
	switch {
	case err == nil:
		return q.HistoryOfRun(background, db.HistoryOfRunParams{
			SetupRunID: sqlite.Value(run), PaneID: sqlite.Value(string(paneID)), MaxRows: limit})
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	return q.HistoryOfPane(background, db.HistoryOfPaneParams{PaneID: sqlite.Value(string(paneID)), MaxRows: limit})
}

// LastUsed is when a pane's agent last reported through a hook or you last
// looked at the pane, from the history of the last Retention; zero when
// neither happened. Unlike a status's since it isn't moved by the check,
// which clears every pane's status when tmux dies.
func LastUsed(st *sqlite.Store, paneID pane.ID) time.Time {
	at, err := db.New(st.DB).LastUsed(background, db.LastUsedParams{PaneID: sqlite.Value(string(paneID)), Hook: SourceHook, Focus: SourceFocus})
	if err != nil {
		return time.Time{} // none, or unreadable, counts as never used
	}
	t, _ := sqlite.ParseTime(at) // an at that isn't a time counts as never
	return t
}

// LatestRunOfPane is the newest setup run recorded in a setup window's
// pane, the run whose status the window shows; "" when none is. It reads
// setup_run's table, which domain-setup owns, until stage 7, as history
// does.
func LatestRunOfPane(q sqlite.DBTX, paneID pane.ID) (qid.Qid, error) {
	run, err := db.New(q).LatestRunOfPane(background, sqlite.Value(string(paneID)))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return qid.Qid(run), err
}

// ClearEarlierRuns deletes the statuses of the setup runs of runID's
// worktree that came before it. A new run starts with no status, and a
// failed run's needs you, hidden behind it, would otherwise stay. It reads
// setup_run's table, which domain-setup owns, until stage 7: setup clears
// them as a run starts, which isn't an Item.
func ClearEarlierRuns(st *sqlite.Store, runID qid.Qid) error {
	return db.New(st.DB).ClearEarlierRuns(background, string(runID))
}

// PruneEvents deletes status history older than Retention.
func PruneEvents(st *sqlite.Store, now time.Time) error {
	return db.New(st.DB).PruneHistory(background, sqlite.Stamp(now.Add(-Retention)))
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
