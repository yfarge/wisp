package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Kind is how the engine runs an activity and finds out, on resume,
// whether it happened.
type Kind string

const (
	Local     Kind = "local"     // commits with its checkpoint; never started
	Checked   Kind = "checked"   // started before it runs; a probe tells whether it happened
	Unchecked Kind = "unchecked" // started before it runs; run again on resume
)

// State is how far an activity got.
type State string

const (
	Pending State = "pending"
	Started State = "started"
	Done    State = "done"
	Failed  State = "failed"
	Undone  State = "undone"
	Skipped State = "skipped"
)

// Row is one activity of a run. Args and Output are JSON; nil is none. An
// empty Error and a zero time are none.
type Row struct {
	Seq                   int
	Name                  string
	Kind                  Kind
	Args                  json.RawMessage
	State                 State
	Attempts              int
	Output                json.RawMessage
	Error                 string
	StartedAt, FinishedAt time.Time
}

// Insert writes a run's activities.
func Insert(tx sqlite.Execer, runID qid.Qid, rows []Row) error {
	q := db.New(tx)
	for _, r := range rows {
		if err := q.InsertActivity(background, insertParams(runID, r)); err != nil {
			return fmt.Errorf("run %s's activity %d (%s): %w", runID, r.Seq, r.Name, err)
		}
	}
	return nil
}

// ForRun reads a run's activities, by seq; nil when it has none.
func ForRun(q sqlite.Tx, runID qid.Qid) ([]Row, error) {
	rows, err := db.New(q).ActivitiesOfRun(background, string(runID))
	if err != nil {
		return nil, err
	}
	var out []Row
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// ForRuns reads these runs' activities, each run's by seq. A run with
// none is left out.
func ForRuns(q sqlite.Tx, ids []qid.Qid) (map[qid.Qid][]Row, error) {
	out := map[qid.Qid][]Row{}
	if len(ids) == 0 {
		return out, nil
	}
	runIDs := make([]string, len(ids))
	for i, id := range ids {
		runIDs[i] = string(id)
	}
	rows, err := db.New(q).ActivitiesOfRuns(background, runIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		id := qid.Qid(r.RunID)
		out[id] = append(out[id], fromRow(r))
	}
	return out, nil
}

// Set writes one row's state, attempts, output, error and times; its name,
// kind and args stay as the plan saved them. A seq the run hasn't is wisp's
// bug, coded internal. Set doesn't check the run's epoch, so it takes only
// a transaction: the engine calls it through run's checkpoint, which checks
// the epoch first in the same transaction.
func Set(tx *sql.Tx, runID qid.Qid, r Row) error {
	n, err := db.New(tx).SetActivity(background, setParams(runID, r))
	if err == nil && n == 0 {
		err = errs.New(errs.Internal, "run %s has no activity %d", runID, r.Seq)
	}
	return err
}
