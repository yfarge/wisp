package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent/internal/db"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// ID is an agent's id: a qid of entity agent.
type ID = qid.Of[qid.Agent]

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
// when it ended. Status reads the pane's harness by it. It is the subquery
// that queries.sql writes out in each of agent's own queries.
//
// TODO(Task 58): domain-status's queries.sql gets its own copy of this
// subquery and status stops calling LatestOf. This function goes then, and
// a test here checks that agent's copy and status's agree.
func LatestOf(paneID string) string {
	return `(SELECT l.id FROM agent l WHERE l.pane_id = ` + paneID + `
		ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)`
}

// Current returns the pane's open agent: the one whose ended_at is NULL.
func Current(st *sqlite.Store, paneID pane.ID) (id ID, ok bool, err error) {
	return current(st.DB, paneID)
}

// CurrentIn is Current inside a transaction, for a write that depends on
// the pane's open agent.
func CurrentIn(q sqlite.Tx, paneID pane.ID) (id ID, ok bool, err error) {
	return current(q, paneID)
}

func current(q sqlite.Tx, paneID pane.ID) (ID, bool, error) {
	id, err := db.New(q).CurrentAgent(background, nullPane(paneID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return ID(id), err == nil, err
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
func Start(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, harness, source, sessionID string) (ID, error) {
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
		last, err := db.New(tx).LatestAgentOfPane(background, nullPane(paneID))
		switch {
		case err == nil:
			return ID(last), reopen(tx, ID(last), paneID, taskID)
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
	if err := db.New(tx).InsertAgent(background, insertParams(id, taskID, paneID, harness, now)); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// End ends the pane's open agent: its harness quit. Only an agent that
// started by startedBy ends, so one started since the quit was seen is
// left alone. Its resume record stays as it is. A pane with no open agent
// is left alone.
func End(st *sqlite.Store, paneID pane.ID, startedBy time.Time) error {
	return db.New(st.DB).EndPaneAgent(background, db.EndPaneAgentParams{
		EndedAt: sqlite.NullText(sqlite.Now()), PaneID: nullPane(paneID), StartedBy: sqlite.Stamp(startedBy),
	})
}

// conversationAgent finds the agent that was last in the conversation
// sessionID, and whether it has ended. agent reads conversation's table
// here until the composer exists (stage 5): conversation sits above agent.
func conversationAgent(tx sqlite.Tx, sessionID string) (id ID, ended, found bool, err error) {
	if sessionID == "" {
		return "", false, false, nil
	}
	row, err := db.New(tx).LastAgentOfConversation(background, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	return ID(row.ID), row.Ended, err == nil, err
}

// end ends an agent now.
func end(tx sqlite.Tx, id ID) error {
	return db.New(tx).EndAgent(background, db.EndAgentParams{EndedAt: sqlite.NullText(sqlite.Now()), ID: string(id)})
}

// reopen makes an ended agent the open agent of a pane, in the pane's
// task, and commits.
func reopen(tx *sql.Tx, id ID, paneID pane.ID, taskID qid.Qid) error {
	if err := db.New(tx).ReopenAgent(background, db.ReopenAgentParams{
		PaneID: nullPane(paneID), TaskID: string(taskID), ID: string(id),
	}); err != nil {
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
func Get(st *sqlite.Store, paneID pane.ID) (Info, error) {
	row, err := db.New(st.DB).ConversationOfPane(background, nullPane(paneID))
	if errors.Is(err, sql.ErrNoRows) {
		return Info{}, nil
	}
	if err != nil {
		return Info{}, err
	}
	return infoFromRow(row), nil
}

// Listed is a live pane with a status and what wisp knows of its agent.
type Listed struct {
	ID          pane.ID // the pane's id
	SessionID   qid.Qid // the pane's session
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
// The setup_pane rule in its query is also written in domain-status's
// paneStatus (domain-status/status/status.go): change both together.
func List(st *sqlite.Store) ([]Listed, error) {
	rows, err := db.New(st.DB).ListedPanes(background)
	if err != nil {
		return nil, err
	}
	var out []Listed
	for _, r := range rows {
		out = append(out, listedFromRow(r))
	}
	return out, nil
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
	PaneID       pane.ID
	SessionID    qid.Qid // the pane's session
	TmuxPane     string
	Command      []string
	Cwd          string
	OwnerPID     int
	OwnerStarted string // the owner's start time, so a reused pid isn't mistaken for it
	RestoreState string
}

// SetResume records the resume command of a pane's open agent, which also
// clears any earlier restore attempt: the agent came back.
func SetResume(st *sqlite.Store, paneID pane.ID, r Resume) error {
	id, ok, err := Current(st, paneID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("pane %s has no agent to record a resume command for", paneID)
	}
	p, err := resumeParams(id, r)
	if err != nil {
		return err
	}
	return db.New(st.DB).SetResume(background, p)
}

// HasResume reports whether a pane's agent has a resume command recorded.
func HasResume(st *sqlite.Store, paneID pane.ID) bool {
	n, err := db.New(st.DB).CountResumes(background, nullPane(paneID))
	if err != nil {
		return false // unreadable counts as none recorded
	}
	return n > 0
}

// SetResumeCwd keeps the directory of a pane's open agent current, when it
// has a resume command.
func SetResumeCwd(st *sqlite.Store, paneID pane.ID, cwd string) error {
	return db.New(st.DB).SetOpenResumeCwd(background, db.SetOpenResumeCwdParams{
		ResumeCwd: sql.NullString{String: cwd, Valid: true}, PaneID: nullPane(paneID),
	})
}

// MoveResumeDirs moves the resume folder of each of a task's agents that
// has one, in the caller's transaction: move gives a folder its new place,
// given the folder and the agent's pane.
func MoveResumeDirs(tx sqlite.Tx, taskID qid.Qid, move func(cwd string, paneID pane.ID) string) error {
	q := db.New(tx)
	rows, err := q.ResumeDirsOfTask(background, string(taskID))
	if err != nil {
		return err
	}
	for _, r := range rows {
		cwd := move(sqlite.Text(r.ResumeCwd), pane.ID(sqlite.Text(r.PaneID)))
		if err := q.SetResumeCwd(background, db.SetResumeCwdParams{
			ResumeCwd: sql.NullString{String: cwd, Valid: true}, ID: r.ID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ClearResume forgets a pane's agent's resume command.
func ClearResume(st *sqlite.Store, paneID pane.ID) error {
	return db.New(st.DB).ClearResume(background, nullPane(paneID))
}

// DeclineResume forgets a pane's agent's resume command because the agent
// asked not to be resumed, and remembers that it asked, so the 5-second
// check doesn't record the same conversation again. The next resume command
// recorded (a new conversation's) replaces the mark.
func DeclineResume(st *sqlite.Store, paneID pane.ID) error {
	return db.New(st.DB).DeclineResume(background, db.DeclineResumeParams{
		RestoreState: sqlite.NullText(RestoreDeclined), PaneID: nullPane(paneID),
	})
}

// ResumeDeclined reports whether a pane's agent cleared its own resume
// command.
func ResumeDeclined(st *sqlite.Store, paneID pane.ID) bool {
	n, err := db.New(st.DB).CountDeclinedResumes(background, db.CountDeclinedResumesParams{
		PaneID: nullPane(paneID), RestoreState: sqlite.NullText(RestoreDeclined),
	})
	if err != nil {
		return false // unreadable counts as not declined
	}
	return n > 0
}

// MarkRestore records a restore attempt on a pane's agent's resume command.
// The process that recorded it is gone, so its owner is dropped too: the
// one being started records itself on SessionStart.
func MarkRestore(st *sqlite.Store, paneID pane.ID, state string) error {
	return db.New(st.DB).MarkRestore(background, db.MarkRestoreParams{
		RestoreState: sqlite.NullText(state), PaneID: nullPane(paneID),
	})
}

// GetResume reads a pane's agent's resume record; Command is nil when it
// has none.
func GetResume(st *sqlite.Store, paneID pane.ID) (Resume, error) {
	rows, err := db.New(st.DB).ResumeOfPane(background, string(paneID))
	if err != nil || len(rows) == 0 {
		return Resume{PaneID: paneID}, err
	}
	return fromResumeRow(rows[0]), nil
}

// Recorded lists the live panes whose agent has a resume command.
func Recorded(st *sqlite.Store) ([]Resume, error) {
	rows, err := db.New(st.DB).RecordedResumes(background)
	if err != nil {
		return nil, err
	}
	var out []Resume
	for _, r := range rows {
		out = append(out, fromResumeRow(db.ResumeOfPaneRow(r)))
	}
	return out, nil
}

// SessionResumes lists a session's panes whose agent has a resume command.
func SessionResumes(st *sqlite.Store, sessionID qid.Qid) ([]Resume, error) {
	rows, err := db.New(st.DB).SessionResumes(background, string(sessionID))
	if err != nil {
		return nil, err
	}
	var out []Resume
	for _, r := range rows {
		out = append(out, fromResumeRow(db.ResumeOfPaneRow(r)))
	}
	return out, nil
}
