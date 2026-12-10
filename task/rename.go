package task

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"wisp/domain-session/snapshot"
	"wisp/gateway/sqlite"
)

// MovePath gives a path's new place after the folder from moved to to; a
// path outside from is unchanged.
func MovePath(p, from, to string) string {
	if p == "" || from == "" {
		return p
	}
	if p == from {
		return to
	}
	if strings.HasPrefix(p, from+string(filepath.Separator)) {
		return to + p[len(from):]
	}
	return p
}

// RenameConflicts lists what stops a task's worktrees taking a new
// name: another worktree of the same repo with it, another session with
// the new tmux session name, or, for a lone worktree, a task with that name.
func RenameConflicts(st *sqlite.Store, members []*Worktree, newName, newSession string) []string {
	var out []string
	for _, m := range members {
		var n int
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM worktrees WHERE ((repo = ? AND repo != '') OR repo_name = ?) AND name = ? AND id != ?", m.Repo, m.RepoName, newName, m.ID).Scan(&n); err != nil {
			// Can't tell, so refuse rather than risk a clash.
			return append(out, fmt.Sprintf("couldn't check %s/%s for a clash: %v", m.RepoName, newName, err))
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s/%s already exists", m.RepoName, newName))
		}
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM tasks WHERE tmux_name = ? AND id != ?", newSession, members[0].TaskID).Scan(&n); err != nil {
		return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newSession, err))
	}
	if n > 0 {
		out = append(out, fmt.Sprintf("a session called %s already exists", newSession))
	}
	if !members[0].InTask {
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM tasks WHERE tmux_name = ? AND is_task = 1", newName).Scan(&n); err != nil {
			return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newName, err))
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("a task called %s exists, and the bare name would mean it", newName))
		}
	}
	return out
}

// Rename gives a task's worktrees a new name and session name, and
// moves every path it records from the old folder to the new: worktrees,
// the snapshot's pane directories and the resume directories.
func Rename(st *sqlite.Store, taskID, newName, newSession, oldFolder, newFolder string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed

	rows, err := tx.Query("SELECT id, path FROM worktrees WHERE task_id = ?", taskID)
	if err != nil {
		return err
	}
	paths := map[string]string{}
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		paths[id] = p
	}
	rows.Close()
	for id, p := range paths {
		if _, err := tx.Exec("UPDATE worktrees SET name = ?, path = ? WHERE id = ?", newName, MovePath(p, oldFolder, newFolder), id); err != nil {
			return err
		}
	}

	var raw *string
	if err := tx.QueryRow("SELECT snapshot FROM tasks WHERE id = ?", taskID).Scan(&raw); err != nil {
		return err
	}
	if raw != nil {
		var snap snapshot.Snapshot
		if json.Unmarshal([]byte(*raw), &snap) == nil {
			for i := range snap.Windows {
				for j := range snap.Windows[i].Panes {
					p := &snap.Windows[i].Panes[j]
					p.Dir = MovePath(p.Dir, oldFolder, newFolder)
				}
			}
			b, _ := json.Marshal(snap)
			s := string(b)
			raw = &s
		}
	}
	if _, err := tx.Exec("UPDATE tasks SET tmux_name = ?, folder = ?, snapshot = ? WHERE id = ?",
		newSession, newFolder, raw, taskID); err != nil {
		return err
	}

	rows, err = tx.Query("SELECT id, resume_cwd FROM panes WHERE task_id = ? AND resume_cwd IS NOT NULL", taskID)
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
	rows.Close()
	for id, cwd := range cwds {
		if _, err := tx.Exec("UPDATE panes SET resume_cwd = ? WHERE id = ?", MovePath(cwd, oldFolder, newFolder), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
