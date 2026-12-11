package run

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// ID is a run's qid.
type ID = qid.Of[qid.Run]

// State is where a run is. Running, Undoing and Parked are unfinished;
// Completed, Cancelled (undone) and Failed are end states.
type State string

const (
	Running   State = "running"
	Undoing   State = "undoing"
	Parked    State = "parked"
	Completed State = "completed"
	Cancelled State = "cancelled"
	Failed    State = "failed"
)

// Owner is the process executing a run: its pid and its start time, as
// process.Started gives it. The zero Owner is none.
type Owner struct {
	PID     int
	Started string
}

// Run is one run of a workflow on a task. Task is the task's name when the
// run started. Input is JSON; nil is none. Caller is who started it, read
// back without its scope. Env is NAME=value pairs, nil once the run ended.
// Pivot is the pivot activity's seq, 0 for none. An empty Reason or Error
// and a zero time are none.
type Run struct {
	ID                            ID
	DisplayID                     string
	Workflow                      string
	Version                       int
	TaskID                        qid.Qid
	Task                          string
	Input                         json.RawMessage
	Caller                        actor.Actor
	Env                           []string
	State                         State
	Pivot                         int    // 0: none
	Reason                        string // why it parked
	Error                         string
	Owner                         Owner // zero: none
	Epoch                         int64
	Cancel                        bool
	MakesTask                     bool
	StartedAt, UpdatedAt, EndedAt time.Time
	Activities                    []activity.Row
}

// keep is how long a run is kept after it ended.
const keep = 30 * 24 * time.Hour

// Insert writes a run and its activities. Env is stored as it is given:
// the caller leaves out what mustn't be stored.
func Insert(tx sqlite.Execer, r Run) error {
	p, err := insertParams(r)
	if err != nil {
		return err
	}
	if err := db.New(tx).InsertRun(background, p); err != nil {
		return fmt.Errorf("run %s: %w", r.ID, err)
	}
	return activity.Insert(tx, r.ID.Qid(), r.Activities)
}

// Get reads a run and its activities: errs.NotFound with none.
func Get(q sqlite.Tx, id ID) (Run, error) {
	rows, err := db.New(q).RunByID(background, string(id))
	if err != nil {
		return Run{}, err
	}
	return one(q, rows, string(id))
}

// Find reads the run that idOrDisplay names, by its qid or its display id:
// errs.NotFound with none.
func Find(q sqlite.Tx, idOrDisplay string) (Run, error) {
	if id, err := qid.ParseOf[qid.Run](idOrDisplay); err == nil {
		return Get(q, id)
	}
	rows, err := db.New(q).RunByDisplayID(background, idOrDisplay)
	if err != nil {
		return Run{}, err
	}
	return one(q, rows, idOrDisplay)
}

// one is the run rows holds, with its activities; errs.NotFound when rows
// is empty. name is what the caller asked for.
func one(q sqlite.Tx, rows []db.WorkflowRun, name string) (Run, error) {
	if len(rows) == 0 {
		return Run{}, errs.New(errs.NotFound, "no workflow run %s", name)
	}
	r, err := fromRow(rows[0])
	if err != nil {
		return Run{}, err
	}
	r.Activities, err = activity.ForRun(q, r.ID.Qid())
	return r, err
}

// Unfinished reads every running, undoing or parked run, with its
// activities, by task id.
func Unfinished(q sqlite.Tx) (map[qid.Qid]Run, error) {
	rows, err := db.New(q).UnfinishedRuns(background)
	if err != nil {
		return nil, err
	}
	runs, err := withActivities(q, rows)
	if err != nil {
		return nil, err
	}
	out := map[qid.Qid]Run{}
	for _, r := range runs {
		out[r.TaskID] = r
	}
	return out, nil
}

// List reads the unfinished runs, and with all the ended ones too, with
// their activities, newest first.
func List(q sqlite.Tx, all bool) ([]Run, error) {
	rows, err := db.New(q).ListRuns(background, all)
	if err != nil {
		return nil, err
	}
	return withActivities(q, rows)
}

// withActivities reads rows' runs and fills in their activities.
func withActivities(q sqlite.Tx, rows []db.WorkflowRun) ([]Run, error) {
	runs, err := fromRows(rows)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	ids := make([]qid.Qid, len(runs))
	for i, r := range runs {
		ids[i] = r.ID.Qid()
	}
	acts, err := activity.ForRuns(q, ids)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		runs[i].Activities = acts[runs[i].ID.Qid()]
	}
	return runs, nil
}

// Sweep deletes every run that ended more than 30 days before now, with
// its activities and lock, and says how many. Their events stay.
func Sweep(tx sqlite.Execer, now time.Time) (int, error) {
	n, err := db.New(tx).SweepRuns(background, sqlite.Stamp(now.Add(-keep)))
	return int(n), err
}

// Checkpoint sets a run's updated_at to at, only while the run's epoch is
// epoch, and reports whether it did. false means another process claimed
// the run (or it is gone): the caller writes nothing more in this
// transaction.
func Checkpoint(tx sqlite.Execer, id ID, epoch int64, at time.Time) (bool, error) {
	n, err := db.New(tx).CheckpointRun(background, db.CheckpointRunParams{
		UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}
