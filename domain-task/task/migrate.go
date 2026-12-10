package task

import (
	"encoding/json"
	"strings"

	eventlog "wisp/domain-platform-events/log"
	"wisp/domain-session/snapshot"
	"wisp/gateway/sqlite"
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

// Migrate moves a task's records into the new layout, in one transaction:
// its worktrees' paths, its name and folder (a task now), the snapshot's
// windows and folders and its agents' folders. e, the migrated event, is
// recorded in the same transaction, so the move is recorded exactly once.
// The task is left marked unfinished (FinishMigrate clears it): its
// settings and session are still to do.
func Migrate(st *sqlite.Store, taskID string, m Move, e eventlog.Event) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	paths, err := idsAnd(tx.Query("SELECT id, path FROM worktrees WHERE task_id = ?", taskID))
	if err != nil {
		return err
	}
	for id, p := range paths {
		if _, err := tx.Exec("UPDATE worktrees SET path = ? WHERE id = ?", m.Path(p, false), id); err != nil {
			return err
		}
	}

	// The snapshot says which panes are in agent windows.
	agentPane := map[string]bool{}
	var raw *string
	if err := tx.QueryRow("SELECT snapshot FROM tasks WHERE id = ?", taskID).Scan(&raw); err != nil {
		return err
	}
	if raw != nil {
		var snap snapshot.Snapshot
		if json.Unmarshal([]byte(*raw), &snap) == nil {
			for i := range snap.Windows {
				w := &snap.Windows[i]
				agent := m.AgentWindow != nil && m.AgentWindow(w.Name)
				for j := range w.Panes {
					p := &w.Panes[j]
					agentPane[p.ID] = agent
					p.Dir = m.Path(p.Dir, agent)
				}
				w.Name = m.Window(w.Name)
			}
			b, _ := json.Marshal(snap)
			s := string(b)
			raw = &s
		}
	}
	if _, err := tx.Exec(`UPDATE tasks SET tmux_name = ?, folder = ?, is_task = 1, snapshot = ?, migrate_finish = 1
		WHERE id = ?`, m.Name, m.Folder, raw, taskID); err != nil {
		return err
	}

	cwds, err := idsAnd(tx.Query("SELECT id, resume_cwd FROM panes WHERE task_id = ? AND resume_cwd IS NOT NULL", taskID))
	if err != nil {
		return err
	}
	for id, cwd := range cwds {
		if _, err := tx.Exec("UPDATE panes SET resume_cwd = ? WHERE id = ?", m.Path(cwd, agentPane[id]), id); err != nil {
			return err
		}
	}
	if err := eventlog.Record(tx, e); err != nil {
		return err
	}
	return tx.Commit()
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
	err := st.DB.QueryRow("SELECT migrate_rebuild, migrate_finish, COALESCE(migrate_name, '') FROM tasks WHERE id = ?", taskID).
		Scan(&m.Rebuild, &m.Finish, &m.Name)
	return m, err
}

// SetMigrateName records the name a task is moving under, before anything
// moves.
func SetMigrateName(st *sqlite.Store, taskID, name string) error {
	_, err := st.DB.Exec("UPDATE tasks SET migrate_name = ? WHERE id = ?", name, taskID)
	return err
}

// SetMigrateRebuild marks a task's session to be built again once the task
// has moved: migrate is about to stop it.
func SetMigrateRebuild(st *sqlite.Store, taskID string) error {
	_, err := st.DB.Exec("UPDATE tasks SET migrate_rebuild = 1 WHERE id = ?", taskID)
	return err
}

// FinishMigrate clears a task's migrate progress: its move is done.
func FinishMigrate(st *sqlite.Store, taskID string) error {
	_, err := st.DB.Exec("UPDATE tasks SET migrate_rebuild = 0, migrate_finish = 0, migrate_name = NULL WHERE id = ?", taskID)
	return err
}

// MigrateUnfinished lists the tasks whose records moved and whose move
// isn't finished.
func MigrateUnfinished(st *sqlite.Store) ([]string, error) {
	rows, err := st.DB.Query("SELECT id FROM tasks WHERE migrate_finish = 1 ORDER BY tmux_name")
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
