package ports

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-setup/ports/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Take is the task's number, giving it the lowest free one first if it has
// none, in the caller's transaction. took says it gave it one now, so the
// block is this caller's to give back.
func Take(tx sqlite.Tx, taskID qid.Qid, now time.Time) (number int, took bool, err error) {
	q := db.New(tx)
	rows, err := q.TakePortBlock(background, takeParams(taskID, now))
	if err != nil {
		return 0, false, err
	}
	n, err := q.PortBlockNumber(background, string(taskID))
	return int(n), rows > 0, err
}

// Free gives the task's block back; a task with none is fine.
func Free(tx sqlite.Execer, taskID qid.Qid) error {
	return db.New(tx).FreePortBlock(background, string(taskID))
}

// Numbers is every task's number, by task id.
func Numbers(q sqlite.Tx) (map[qid.Qid]int, error) {
	rows, err := db.New(q).PortBlockNumbers(background)
	if err != nil {
		return nil, err
	}
	numbers := make(map[qid.Qid]int, len(rows))
	for _, r := range rows {
		numbers[qid.Qid(r.TaskID)] = int(r.Number)
	}
	return numbers, nil
}

// Number is the task's number: 0 when it has none, before its first setup.
func Number(q sqlite.Tx, taskID qid.Qid) (int, error) {
	n, err := db.New(q).PortBlockNumber(background, string(taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return int(n), err
}

// Block is a number's 10 ports: 20000 + 10 × number, and the 9 after it.
// The setup scripts listen there through WISP_NUMBER.
func Block(n int) (first, last int) {
	first = 20000 + 10*n
	return first, first + 9
}
