package ports

import (
	"time"

	"wisp/lib/gateway/sqlite"
)

// Take is the task's number, giving it the lowest free one first if it has
// none, in the caller's transaction.
func Take(tx sqlite.Tx, taskID string, now time.Time) (int, error) {
	// WHERE true: SQLite needs a WHERE on an INSERT ... SELECT that has an
	// upsert clause.
	if _, err := tx.Exec(`INSERT INTO port_block (task_id, number, assigned_at)
		SELECT ?, (
		  SELECT MIN(n) FROM (SELECT 1 AS n UNION ALL SELECT number + 1 FROM port_block)
		  WHERE n NOT IN (SELECT number FROM port_block)), ?
		WHERE true
		ON CONFLICT(task_id) DO NOTHING`, taskID, sqlite.Stamp(now)); err != nil {
		return 0, err
	}
	var n int
	err := tx.QueryRow(`SELECT number FROM port_block WHERE task_id = ?`, taskID).Scan(&n)
	return n, err
}

// Free gives the task's block back; a task with none is fine.
func Free(tx sqlite.Execer, taskID string) error {
	_, err := tx.Exec(`DELETE FROM port_block WHERE task_id = ?`, taskID)
	return err
}
