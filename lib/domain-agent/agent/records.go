package agent

import (
	"context"
	"database/sql"
	"encoding/hex"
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
	id, err := db.New(q).CurrentAgent(background, sqlite.Value(string(paneID)))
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
//
// An agent it reopens holds no token: the one it held before it ended
// stays dead.
func Start(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, harness, source, sessionID string) (ID, error) {
	return StartWithToken(st, paneID, taskID, harness, source, sessionID, nil)
}

// StartWithToken starts the pane's agent as Start does and, in the same
// transaction, stores the hash of the token that token makes for it
// (SetTokenHash), so no agent it starts or reopens is left holding no
// token, or an old one. When token fails, nothing changes. A nil token is
// Start.
func StartWithToken(st *sqlite.Store, paneID pane.ID, taskID qid.Qid, harness, source, sessionID string, token func(ID) ([32]byte, error)) (ID, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	id, _, err := StartIn(tx, paneID, taskID, harness, source, sessionID, time.Time{})
	if err != nil {
		return "", err
	}
	if token != nil {
		hash, err := token(id)
		if err != nil {
			return "", err
		}
		if err := SetTokenHash(tx, id, hash); err != nil {
			return "", err
		}
	}
	return id, tx.Commit()
}

// StartIn is Start inside the caller's transaction, as of at: the time
// the harness's hook ran. The agent it begins starts at at, and one it
// ends ends at at. A zero at is now, and always applies.
//
// A start older than what the pane holds doesn't apply: it returns
// applies false, and changes nothing.
//   - When the pane's open agent started after at, StartIn keeps it,
//     whatever the source: a late SessionStart can't end a newer agent,
//     and a late hook's change belongs to the agent before it.
//   - When the pane has no open agent and its last agent ended after at,
//     StartIn begins none and returns no id: a late hook makes no agent
//     that nothing will end.
func StartIn(tx *sql.Tx, paneID pane.ID, taskID qid.Qid, harness, source, sessionID string, at time.Time) (id ID, applies bool, err error) {
	cur, open, err := current(tx, paneID)
	if err != nil {
		return "", false, err
	}
	if !at.IsZero() {
		stamp := sqlite.Stamp(at)
		if open {
			started, err := db.New(tx).AgentStartedAt(background, string(cur))
			if err != nil {
				return "", false, err
			}
			if stamp < started {
				return cur, false, nil
			}
		} else {
			ended, err := db.New(tx).LastEndOfPane(background, sqlite.Value(string(paneID)))
			if err != nil {
				return "", false, err
			}
			if ended != "" && stamp < ended {
				return "", false, nil
			}
		}
	} else {
		at = time.Now()
	}
	id, err = start(tx, cur, open, paneID, taskID, harness, source, sessionID, at)
	return id, err == nil, err
}

// start is Start's choice of agent, in tx, which it doesn't commit. cur
// is the pane's open agent, when open.
func start(tx *sql.Tx, cur ID, open bool, paneID pane.ID, taskID qid.Qid, harness, source, sessionID string, at time.Time) (ID, error) {
	switch source {
	case SourceClear, SourceCompact, SourceHook:
		if open {
			return cur, nil
		}
	case SourceRestore:
		if open {
			return cur, nil
		}
		last, err := db.New(tx).LatestAgentOfPane(background, sqlite.Value(string(paneID)))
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
				if err := end(tx, cur, at); err != nil {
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
		if err := end(tx, cur, at); err != nil {
			return "", err
		}
	}
	id := qid.NewOf[qid.Agent](time.Now())
	if err := db.New(tx).InsertAgent(background, insertParams(id, taskID, paneID, harness, at)); err != nil {
		return "", err
	}
	return id, nil
}

// End ends the pane's open agent: its harness quit. Only an agent that
// started by startedBy ends, so one started since the quit was seen is
// left alone. Its resume record stays as it is. A pane with no open agent
// is left alone.
func End(st *sqlite.Store, paneID pane.ID, startedBy time.Time) error {
	return EndIn(st.DB, paneID, startedBy, time.Time{})
}

// EndIn is End in the caller's transaction, stamping the agent it ends
// endedAt: the time its harness quit. A zero endedAt is now.
func EndIn(q sqlite.Execer, paneID pane.ID, startedBy, endedAt time.Time) error {
	if endedAt.IsZero() {
		endedAt = time.Now()
	}
	return db.New(q).EndPaneAgent(background, db.EndPaneAgentParams{
		EndedAt: sqlite.NullText(sqlite.Stamp(endedAt)), PaneID: sqlite.Value(string(paneID)), StartedBy: sqlite.Stamp(startedBy),
	})
}

// conversationAgent finds the agent that was last in the conversation
// sessionID, and whether it has ended. agent reads conversation's table
// here, a join of two folders of domain-agent: conversation sits above
// agent.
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

// end ends an agent at at.
func end(tx sqlite.Tx, id ID, at time.Time) error {
	return db.New(tx).EndAgent(background, db.EndAgentParams{EndedAt: sqlite.NullText(sqlite.Stamp(at)), ID: string(id)})
}

// reopen makes an ended agent the open agent of a pane, in the pane's
// task, holding no token.
func reopen(tx *sql.Tx, id ID, paneID pane.ID, taskID qid.Qid) error {
	return db.New(tx).ReopenAgent(background, db.ReopenAgentParams{
		PaneID: sqlite.Value(string(paneID)), TaskID: string(taskID), ID: string(id),
	})
}

// Info is what wisp knows of the conversation a pane's agent is in, for the
// composer (through conversation.Latest), restore and notify.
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
// table here, a join of two folders of domain-agent.
func Get(st *sqlite.Store, paneID pane.ID) (Info, error) {
	row, err := db.New(st.DB).ConversationOfPane(background, sqlite.Value(string(paneID)))
	if errors.Is(err, sql.ErrNoRows) {
		return Info{}, nil
	}
	if err != nil {
		return Info{}, err
	}
	return infoFromRow(row), nil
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
	return SetResumeIn(st.DB, paneID, r)
}

// SetResumeIn is SetResume in the caller's transaction.
func SetResumeIn(q sqlite.Tx, paneID pane.ID, r Resume) error {
	id, ok, err := current(q, paneID)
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
	return db.New(q).SetResume(background, p)
}

// HasResume reports whether a pane's agent has a resume command recorded.
func HasResume(st *sqlite.Store, paneID pane.ID) bool {
	n, err := db.New(st.DB).CountResumes(background, sqlite.Value(string(paneID)))
	if err != nil {
		return false // unreadable counts as none recorded
	}
	return n > 0
}

// SetResumeCwd keeps the directory of a pane's open agent current, when it
// has a resume command.
func SetResumeCwd(st *sqlite.Store, paneID pane.ID, cwd string) error {
	return SetResumeCwdIn(st.DB, paneID, cwd)
}

// SetResumeCwdIn is SetResumeCwd in the caller's transaction.
func SetResumeCwdIn(q sqlite.Execer, paneID pane.ID, cwd string) error {
	return db.New(q).SetOpenResumeCwd(background, db.SetOpenResumeCwdParams{
		ResumeCwd: sqlite.Value(cwd), PaneID: sqlite.Value(string(paneID)),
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
			ResumeCwd: sqlite.Value(cwd), ID: r.ID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ClearResume forgets a pane's agent's resume command.
func ClearResume(st *sqlite.Store, paneID pane.ID) error {
	return db.New(st.DB).ClearResume(background, sqlite.Value(string(paneID)))
}

// DeclineResume forgets a pane's agent's resume command because the agent
// asked not to be resumed, and remembers that it asked, so the 5-second
// check doesn't record the same conversation again. The next resume command
// recorded (a new conversation's) replaces the mark.
func DeclineResume(st *sqlite.Store, paneID pane.ID) error {
	return DeclineResumeIn(st.DB, paneID)
}

// DeclineResumeIn is DeclineResume in the caller's transaction.
func DeclineResumeIn(q sqlite.DBTX, paneID pane.ID) error {
	return db.New(q).DeclineResume(background, db.DeclineResumeParams{
		RestoreState: sqlite.NullText(RestoreDeclined), PaneID: sqlite.Value(string(paneID)),
	})
}

// ResumeDeclined reports whether a pane's agent cleared its own resume
// command.
func ResumeDeclined(st *sqlite.Store, paneID pane.ID) bool {
	n, err := db.New(st.DB).CountDeclinedResumes(background, db.CountDeclinedResumesParams{
		PaneID: sqlite.Value(string(paneID)), RestoreState: sqlite.NullText(RestoreDeclined),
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
		RestoreState: sqlite.Value(state), PaneID: sqlite.Value(string(paneID)),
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

// Agent is one agent's row, as a caller check needs it.
type Agent struct {
	ID        ID
	TaskID    qid.Qid
	PaneID    pane.ID // empty when its pane is gone
	Harness   string
	Open      bool     // it hasn't ended
	HasToken  bool     // a token was issued for it
	TokenHash [32]byte // the sha256 of the newest token's secret, when HasToken
}

// ByID reads an agent by its id; ok is false when there is none.
func ByID(q sqlite.DBTX, id ID) (a Agent, ok bool, err error) {
	row, err := db.New(q).AgentByID(background, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, false, nil
	}
	if err != nil {
		return Agent{}, false, err
	}
	a = Agent{ID: ID(row.ID), TaskID: qid.Qid(row.TaskID), PaneID: pane.ID(sqlite.Text(row.PaneID)), Harness: row.Harness, Open: row.Open}
	if row.TokenHash.Valid {
		raw, err := hex.DecodeString(row.TokenHash.String)
		if err != nil || len(raw) != len(a.TokenHash) {
			return Agent{}, false, fmt.Errorf("agent %s has a token_hash that isn't a sha256 in hex", id)
		}
		a.HasToken = true
		copy(a.TokenHash[:], raw)
	}
	return a, true, nil
}

// SetTokenHash stores the hash of the agent's newest secret, as lowercase
// hex; the old one stops matching. It refuses an agent that doesn't exist.
func SetTokenHash(q sqlite.Execer, id ID, hash [32]byte) error {
	n, err := db.New(q).SetTokenHash(background, db.SetTokenHashParams{
		TokenHash: sqlite.Value(hex.EncodeToString(hash[:])), ID: string(id),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no agent %s to give a token", id)
	}
	return nil
}

// SetFirstTokenHash stores the hash of an open agent's first token, when
// it holds none: a token it holds is never replaced here. It reports
// whether it stored it.
func SetFirstTokenHash(q sqlite.Execer, id ID, hash [32]byte) (bool, error) {
	n, err := db.New(q).SetFirstTokenHash(background, db.SetFirstTokenHashParams{
		TokenHash: sqlite.Value(hex.EncodeToString(hash[:])), ID: string(id),
	})
	return n == 1, err
}
