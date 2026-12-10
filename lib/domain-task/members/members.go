package members

import (
	"database/sql"
	"errors"

	"wisp/lib/gateway/sqlite"
)

// Add puts a worktree in a task, in the caller's transaction. A worktree
// already in a task can't be added again.
func Add(tx sqlite.Execer, taskID, worktreeID string) error {
	_, err := tx.Exec("INSERT INTO task_member (worktree_id, task_id) VALUES (?, ?)", worktreeID, taskID)
	return err
}

// Remove takes a worktree out of its task. A worktree in no task is fine.
func Remove(tx sqlite.Execer, worktreeID string) error {
	_, err := tx.Exec("DELETE FROM task_member WHERE worktree_id = ?", worktreeID)
	return err
}

// TaskOf gives the id of the task a worktree is in, "" when none.
func TaskOf(q sqlite.Tx, worktreeID string) (string, error) {
	var taskID string
	err := q.QueryRow("SELECT task_id FROM task_member WHERE worktree_id = ?", worktreeID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return taskID, err
}

// WorktreesOf gives the ids of a task's worktrees, in no order.
func WorktreesOf(q sqlite.Tx, taskID string) ([]string, error) {
	rows, err := q.Query("SELECT worktree_id FROM task_member WHERE task_id = ?", taskID)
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

// All maps each worktree in a task to its task's id.
func All(q sqlite.Tx) (map[string]string, error) {
	rows, err := q.Query("SELECT worktree_id, task_id FROM task_member")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var worktreeID, taskID string
		if err := rows.Scan(&worktreeID, &taskID); err != nil {
			return nil, err
		}
		out[worktreeID] = taskID
	}
	return out, rows.Err()
}
