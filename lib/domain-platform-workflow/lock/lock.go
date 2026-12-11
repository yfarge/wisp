package lock

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/lock/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Take gives key to runID; holder is the run that has it, "" when taken.
// The run that already has key takes it again. A run that holds another
// key is refused: a run holds one key at most.
func Take(tx sqlite.Tx, key string, runID qid.Qid) (holder qid.Qid, err error) {
	q := db.New(tx)
	if err := q.TakeLock(background, db.TakeLockParams{Key: key, RunID: string(runID)}); err != nil {
		return "", fmt.Errorf("run %s taking %s: %w", runID, key, err)
	}
	h, err := q.LockHolder(background, key)
	if err != nil {
		return "", err
	}
	if qid.Qid(h) == runID {
		return "", nil
	}
	return qid.Qid(h), nil
}

// Holder is the run that holds key, "" for none.
func Holder(q sqlite.Tx, key string) (qid.Qid, error) {
	h, err := db.New(q).LockHolder(background, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return qid.Qid(h), err
}

// Release frees the key runID holds; a run that holds none changes
// nothing.
func Release(tx sqlite.Execer, runID qid.Qid) error {
	return db.New(tx).ReleaseLock(background, string(runID))
}
