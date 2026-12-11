package ports

import (
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-setup/ports/internal/db"
	"wisp/lib/gateway/sqlite"
)

// takeParams is a new port block's row: the task and the time it was given
// its number. The number itself is chosen by the statement.
func takeParams(taskID qid.Qid, now time.Time) db.TakePortBlockParams {
	return db.TakePortBlockParams{TaskID: string(taskID), AssignedAt: sqlite.Stamp(now)}
}
