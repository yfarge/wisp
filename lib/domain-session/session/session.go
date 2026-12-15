package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/session/internal/db"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Session is a tmux session wisp keeps: its id (the @ws_session tag), the
// key its owner gave it, its tmux name, whether it was stopped on purpose,
// and the window it was last on. The id and key are a task's qid, which
// session doesn't interpret.
type Session struct {
	ID, Key    qid.Qid
	Name       string // tmux name
	Stopped    bool
	LastWindow string
}

// Create records a session for key, named tmuxName in tmux, in the
// caller's transaction. Its id is its key, its task's qid: sessions get no
// qid of their own, so a session's @ws_session tag names its task.
func Create(tx sqlite.Execer, key qid.Qid, tmuxName string) (id qid.Qid, err error) {
	id = key
	if err := db.New(tx).InsertSession(background, db.InsertSessionParams{ID: string(id), Key: string(key), TmuxName: tmuxName}); err != nil {
		return "", fmt.Errorf("session '%s': %w", tmuxName, err)
	}
	return id, nil
}

// ErrNoSession is the error a write to a session that doesn't exist
// wraps.
var ErrNoSession = errs.New(errs.NotFound, "no session")

// Get reads one session: the zero Session when there's none.
func Get(st *sqlite.Store, id qid.Qid) (Session, error) {
	return GetIn(st.DB, id)
}

// GetIn is Get inside a transaction, for a write that depends on the
// session.
func GetIn(q sqlite.Tx, id qid.Qid) (Session, error) {
	r, err := db.New(q).GetSession(background, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, nil
	}
	if err != nil {
		return Session{}, err
	}
	return fromRow(r), nil
}

// All reads every session.
func All(st *sqlite.Store) ([]Session, error) {
	return AllIn(st.DB)
}

// AllIn is All inside the caller's transaction, so a read of several
// owners' tables sees one moment.
func AllIn(q sqlite.Tx) ([]Session, error) {
	rows, err := db.New(q).ListSessions(background)
	if err != nil {
		return nil, err
	}
	var out []Session
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// RunningWindow is a window of a running tmux session.
type RunningWindow struct {
	ID    string // @N
	Index int
	Name  string
}

// Tagged is the name of the running tmux session tagged with the task
// key (its @ws_session), "" when none is: the session wisp made for the
// task, under whatever name you gave it in tmux since.
func Tagged(key qid.Qid) string { return tmux.SessionWithID(string(key)) }

// FindTagged is Tagged, with tmux's error: a tmux that fails, other than
// for no server running, is an error, not "no session".
func FindTagged(key qid.Qid) (string, error) { return tmux.FindSessionWithID(string(key)) }

// Running is every running tmux session's windows in order, by session
// name: one tmux call. No server running gives an empty map and no error.
// Output where no window parses is an error.
func Running() (map[string][]RunningWindow, error) { return RunningContext(context.Background()) }

// RunningContext is Running, killing tmux once ctx ends.
func RunningContext(ctx context.Context) (map[string][]RunningWindow, error) {
	out, err := tmux.ListAllWindowsContext(ctx, "#{session_name}\t#{window_id}\t#{window_index}\t#{window_name}")
	if errors.Is(err, tmux.ErrNoServer) {
		return map[string][]RunningWindow{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseWindows(out)
}

// parseWindows reads Running's tmux output. Output where no line parses is
// an error, so a format tmux mangled never reads as nothing running.
func parseWindows(out string) (map[string][]RunningWindow, error) {
	running := map[string][]RunningWindow{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\t", 4)
		if len(f) != 4 {
			continue
		}
		index, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		running[f[0]] = append(running[f[0]], RunningWindow{ID: f[1], Index: index, Name: f[3]})
	}
	if len(running) == 0 && strings.TrimSpace(out) != "" {
		return nil, fmt.Errorf("tmux list-windows: no window in %q", firstLine(out))
	}
	for _, ws := range running {
		sort.SliceStable(ws, func(i, j int) bool { return ws[i].Index < ws[j].Index })
	}
	return running, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// Rename gives a session a new tmux name, in the caller's transaction.
func Rename(tx sqlite.Execer, id qid.Qid, tmuxName string) error {
	n, err := db.New(tx).RenameSession(background, db.RenameSessionParams{TmuxName: tmuxName, ID: string(id)})
	return wroteOne(n, err, id)
}

// SetStopped records whether a session was stopped on purpose, in the
// caller's transaction.
func SetStopped(tx sqlite.Execer, id qid.Qid, stopped bool) error {
	n, err := db.New(tx).SetSessionStopped(background, db.SetSessionStoppedParams{Stopped: stopped, ID: string(id)})
	return wroteOne(n, err, id)
}

// Delete removes a session, in the caller's transaction. Its snapshot goes
// with it.
func Delete(tx sqlite.Execer, id qid.Qid) error {
	return db.New(tx).DeleteSession(background, string(id))
}

// wroteOne turns the result of an update of session id into an error when
// it failed or found no such session.
func wroteOne(rows int64, err error, id qid.Qid) error {
	if err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("%w %s", ErrNoSession, id)
	}
	return nil
}
