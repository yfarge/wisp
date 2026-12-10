package task

import (
	"strings"

	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

// Move is how wisp migrate moves a task from the old layout: the folder
// From goes to To, and the task, named Name, has Folder as its folder
// after. For a task, To is Folder. A lone worktree (Repo is its repo's
// name) becomes a task's one worktree: From is the worktree, To is
// Folder/<repo>, its agents go to the task folder, as a task's agents
// run there, and its other windows are named <repo>:<window>, as a task
// names them.
type Move struct {
	Name, From, To, Folder string
	Repo                   string
	// AgentWindow reports whether a window is an agent's, which keeps its
	// name and whose panes at the worktree go to the task folder.
	AgentWindow func(window string) bool
}

// Path is where a recorded path goes: agent is for an agent's folder,
// which goes to the task folder when it was the lone worktree itself.
func (m Move) Path(p string, agent bool) string {
	if agent && p == m.From && m.From != "" {
		return m.Folder
	}
	return MovePath(p, m.From, m.To)
}

// Window is a window's name after the move.
func (m Move) Window(name string) string {
	if m.Repo == "" || strings.Contains(name, ":") || (m.AgentWindow != nil && m.AgentWindow(name)) {
		return name
	}
	return m.Repo + ":" + name
}

// Migrate moves a task's records into the new layout, in the caller's
// transaction: its worktrees' paths, and its name and folder (a task now).
// The name is the session's (domain-session); it is written here until
// sessions get their own table. e, the migrated event, is recorded in the
// same transaction, so the move is recorded exactly once. The caller moves
// the snapshot's windows and folders (session.MoveSnapshotDirs) and its
// agents' folders (agent.MoveResumeDirs) in that transaction too. The task
// is left marked unfinished (FinishMigrate clears it): its settings and
// session are still to do.
func Migrate(tx sqlite.Tx, taskID string, m Move, e eventlog.Event) error {
	paths, err := idsAnd(tx.Query("SELECT id, path FROM worktree WHERE task_id = ?", taskID))
	if err != nil {
		return err
	}
	for id, p := range paths {
		if _, err := tx.Exec("UPDATE worktree SET path = ? WHERE id = ?", m.Path(p, false), id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE task SET tmux_name = ?, folder = ?, is_task = 1, migrate_finish = 1
		WHERE id = ?`, m.Name, m.Folder, taskID); err != nil {
		return err
	}
	return eventlog.Record(tx, e)
}

// idsAnd reads rows of (id, value) into a map, closing them.
func idsAnd(rows interface {
	Next() bool
	Scan(...any) error
	Close() error
	Err() error
}, err error) (map[string]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

// MigrateState is wisp migrate's progress on a task.
type MigrateState struct {
	Rebuild bool   // migrate stopped its session, to build it again once moved
	Finish  bool   // its records moved; its settings and session are still to do
	Name    string // the name it's moving under, once a move began
}

// GetMigrateState reads a task's migrate progress.
func GetMigrateState(st *sqlite.Store, taskID string) (MigrateState, error) {
	var m MigrateState
	err := st.DB.QueryRow("SELECT migrate_rebuild, migrate_finish, COALESCE(migrate_name, '') FROM task WHERE id = ?", taskID).
		Scan(&m.Rebuild, &m.Finish, &m.Name)
	return m, err
}

// SetMigrateName records the name a task is moving under, before anything
// moves.
func SetMigrateName(st *sqlite.Store, taskID, name string) error {
	_, err := st.DB.Exec("UPDATE task SET migrate_name = ? WHERE id = ?", name, taskID)
	return err
}

// SetMigrateRebuild marks a task's session to be built again once the task
// has moved: migrate is about to stop it.
func SetMigrateRebuild(st *sqlite.Store, taskID string) error {
	_, err := st.DB.Exec("UPDATE task SET migrate_rebuild = 1 WHERE id = ?", taskID)
	return err
}

// FinishMigrate clears a task's migrate progress: its move is done.
func FinishMigrate(st *sqlite.Store, taskID string) error {
	_, err := st.DB.Exec("UPDATE task SET migrate_rebuild = 0, migrate_finish = 0, migrate_name = NULL WHERE id = ?", taskID)
	return err
}

// MigrateUnfinished lists the tasks whose records moved and whose move
// isn't finished.
func MigrateUnfinished(st *sqlite.Store) ([]string, error) {
	rows, err := st.DB.Query("SELECT id FROM task WHERE migrate_finish = 1 ORDER BY tmux_name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
