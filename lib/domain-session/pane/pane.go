package pane

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// ID is a pane's id: a qid of entity pane. It is the tmux @ws_pane tag.
type ID = qid.Of[qid.Pane]

// Tag is the tmux pane option that holds a pane's ID.
const Tag = "@ws_pane"

// setupWindow is the base name of the window a repo's setup runs in.
const setupWindow = "setup"

// SetupWindowName is the window a worktree's setup runs in: "<repo>:setup"
// in a task, so each repo's runs side by side, and "setup" for a record
// from the old layout, whose session may still be running from before
// migrate.
func SetupWindowName(repoName string, inTask bool) string {
	if inTask {
		return repoName + ":" + setupWindow
	}
	return setupWindow
}

// IsSetupWindow reports whether a window is a setup window, either name
// SetupWindowName gives.
func IsSetupWindow(name string) bool {
	return name == setupWindow || strings.HasSuffix(name, ":"+setupWindow)
}

// Pane is a pane's registration: wisp's id for it, the session it belongs
// to, and where it is in tmux.
type Pane struct {
	ID        ID
	SessionID qid.Qid
	TmuxPane  string // %N while live
	Window    string // tmux window id, @N
}

// Register records a pane in its session, created now, or updates where it
// is. A pane registered again keeps its session and creation time. It is
// one statement, so two processes registering the same new pane at once
// leave one row. It refuses an id that isn't a pane qid.
func Register(st *sqlite.Store, p Pane) error {
	return RegisterIn(st.DB, p)
}

// RegisterIn is Register in the caller's transaction.
func RegisterIn(q sqlite.Execer, p Pane) error {
	displayID, err := displayIDOf(p.ID)
	if err != nil {
		return err
	}
	return db.New(q).RegisterPane(background, registerParams(p, displayID, sqlite.Now()))
}

// Insert adds a pane that isn't registered yet to its session, created
// now, inside the caller's transaction. An empty tmux pane or window is
// stored as none. It refuses an id that isn't a pane qid.
func Insert(tx sqlite.Execer, p Pane) error {
	displayID, err := displayIDOf(p.ID)
	if err != nil {
		return err
	}
	return db.New(tx).InsertPane(background, insertParams(p, displayID, sqlite.Now()))
}

// Get reads one pane: the zero Pane when there's none.
func Get(q sqlite.Tx, id ID) (Pane, error) {
	r, err := db.New(q).GetPane(background, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return Pane{}, nil
	}
	if err != nil {
		return Pane{}, err
	}
	return fromRow(r), nil
}

// ByDisplayID is the id of the pane with this display id, "" when none has
// it. A tmux tag set before migration 16 holds a display id.
func ByDisplayID(q sqlite.Tx, displayID string) (ID, error) {
	id, err := db.New(q).PaneIDByDisplayID(background, displayID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ID(id), err
}

// Place updates where a pane is, inside the caller's transaction. An empty
// tmux pane or window keeps the one recorded.
func Place(tx sqlite.Execer, id ID, tmuxPane, window string) error {
	return db.New(tx).PlacePane(background, db.PlacePaneParams{
		TmuxPane: sqlite.NullText(tmuxPane), Window: sqlite.NullText(window), ID: string(id)})
}

// Forget drops a pane's tmux place: it's gone.
func Forget(st *sqlite.Store, id ID) error {
	return db.New(st.DB).ForgetPane(background, string(id))
}

// Of finds the tmux pane a process runs in by following its parents
// up to a pane's shell. parents maps pid to parent pid; panePids maps each
// pane's shell pid to its %N.
func Of(pid int, parents map[int]int, panePids map[int]string) string {
	for i := 0; i < 64 && pid > 1; i++ {
		if p, ok := panePids[pid]; ok {
			return p
		}
		pid = parents[pid]
	}
	return ""
}
