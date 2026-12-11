package ports

import (
	"context"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-setup/ports/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Take is the task's number, giving it the lowest free one first if it has
// none, in the caller's transaction.
func Take(tx sqlite.Tx, taskID qid.Qid, now time.Time) (int, error) {
	q := db.New(tx)
	if err := q.TakePortBlock(background, takeParams(taskID, now)); err != nil {
		return 0, err
	}
	n, err := q.PortBlockNumber(background, string(taskID))
	return int(n), err
}

// Free gives the task's block back; a task with none is fine.
func Free(tx sqlite.Execer, taskID qid.Qid) error {
	return db.New(tx).FreePortBlock(background, string(taskID))
}
