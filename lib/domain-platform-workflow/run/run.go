package run

import (
	"context"
	"database/sql"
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
// back without its scope. Env is NAME=value pairs without secret-named
// variables (Storable); the engine clears it in the transaction that ends
// the run, and nil is none.
// Pivot is the pivot activity's seq, 0 for none; ParkedSeq is the seq of
// the activity a parked run parked at, 0 when it isn't parked (At reads
// it). Undo is set once the run has started undoing, and a park keeps
// it: resuming a run parked with Undo set finishes its undo. An empty
// Reason or Error and a zero time are none.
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
	ParkedSeq                     int    // 0: none
	Error                         string
	Owner                         Owner // zero: none
	Epoch                         int64
	Cancel                        bool
	Undo                          bool // it started undoing
	MakesTask                     bool
	StartedAt, UpdatedAt, EndedAt time.Time
	Activities                    []activity.Row
}

// keep is how long a run is kept after it ended.
const keep = 30 * 24 * time.Hour

// Insert writes a run and its activities. Env is stored through
// Storable, so no caller stores a secret-named variable.
func Insert(tx sqlite.Execer, r Run) error {
	if r.Env != nil {
		r.Env = Storable(r.Env)
	}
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

// Held is Decisions 12 and 14 for the unfinished run that holds the task
// taskID, met before a command plans: nil for none, the parked error for
// a parked one, else busy, which wispd's runner meets (an interrupted one
// it resumes, as Start does).
func Held(q sqlite.Tx, taskID qid.Qid) error {
	unfinished, err := Unfinished(q)
	if err != nil {
		return err
	}
	h, held := unfinished[taskID]
	switch {
	case !held:
		return nil
	case h.State == Parked:
		return &ParkedError{Run: h, Held: true}
	}
	return &BusyError{Holder: h}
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
// the run (or it is gone): the caller writes nothing more in tx. It takes
// only a transaction, because the writes it guards must share it.
func Checkpoint(tx *sql.Tx, id ID, epoch int64, at time.Time) (bool, error) {
	n, err := db.New(tx).CheckpointRun(background, db.CheckpointRunParams{
		UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}

// setActivity is the one way the engine writes an activity's row: in tx,
// only after Checkpoint found the run's epoch still epoch. false means the
// run was lost and nothing was written.
func setActivity(tx *sql.Tx, id ID, epoch int64, at time.Time, r activity.Row) (bool, error) {
	ok, err := Checkpoint(tx, id, epoch, at)
	if err != nil || !ok {
		return false, err
	}
	return true, activity.Set(tx, id.Qid(), r)
}

// claim gives the run at epoch to owner, as state, and bumps its epoch.
// false means another process claimed it first.
func claim(tx *sql.Tx, id ID, epoch int64, owner Owner, state State, at time.Time) (bool, error) {
	n, err := db.New(tx).ClaimRun(background, db.ClaimRunParams{
		OwnerPid: nullInt(owner.PID), OwnerStarted: sqlite.NullText(owner.Started), State: string(state),
		UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}

// park parks the run at epoch with reason, at the activity whose seq is
// seq, and leaves it unowned. It keeps its lock. false means the run was
// lost.
func park(tx *sql.Tx, id ID, epoch int64, reason string, seq int, at time.Time) (bool, error) {
	n, err := db.New(tx).ParkRun(background, db.ParkRunParams{
		Reason: sqlite.NullText(reason), ParkedSeq: nullInt(seq), UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}

// end puts the run at epoch in an end state, with errText ("" for none):
// ended_at is at, and its owner and environment are cleared. false means
// the run was lost.
func end(tx *sql.Tx, id ID, epoch int64, state State, errText string, at time.Time) (bool, error) {
	n, err := db.New(tx).EndRun(background, db.EndRunParams{
		State: string(state), Error: sqlite.NullText(errText), EndedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}

// startUndo puts the run at epoch into undoing. cancelled says it ends
// cancelled rather than failed; errText is a failure's error ("" for
// none). false means the run was lost.
func startUndo(tx *sql.Tx, id ID, epoch int64, cancelled bool, errText string, at time.Time) (bool, error) {
	n, err := db.New(tx).UndoRun(background, db.UndoRunParams{
		Cancel: cancelled, Error: sqlite.NullText(errText), UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch,
	})
	return n > 0, err
}

// release leaves the run at epoch with no owner, in its state, keeping
// its lock. false means the run was lost.
func release(tx *sql.Tx, id ID, epoch int64, at time.Time) (bool, error) {
	n, err := db.New(tx).ReleaseRun(background, db.ReleaseRunParams{UpdatedAt: sqlite.Stamp(at), ID: string(id), Epoch: epoch})
	return n > 0, err
}

// requestCancel marks an unfinished run to be cancelled; false means it
// has ended (or is gone).
func requestCancel(q sqlite.Execer, id ID) (bool, error) {
	n, err := db.New(q).RequestCancel(background, string(id))
	return n > 0, err
}

// cancelRequested reports whether the run is marked to be cancelled.
func cancelRequested(q sqlite.Tx, id ID) (bool, error) {
	return db.New(q).CancelRequested(background, string(id))
}

// At is the activity the run is at: where a parked run parked; for an
// undoing run (or one parked while undoing), its last done or started
// activity, which it undoes next; else its first that isn't done, which
// runs next. An ended run is at none, "".
func (r Run) At() string {
	if ended(r) {
		return ""
	}
	seq := r.ParkedSeq
	if seq == 0 {
		seq = nextSeq(r.Activities, r.undoing())
	}
	for _, a := range r.Activities {
		if a.Seq == seq {
			return a.Name
		}
	}
	return "its start"
}

// undoing reports whether r is being undone: undoing, or parked while it
// was undone.
func (r Run) undoing() bool {
	return r.State == Undoing || (r.State == Parked && r.Undo)
}

// nextSeq is the seq of the activity a run does next: undoing, its last
// done or started one; else its first that isn't done, or its last when
// every one is. 0 is none.
func nextSeq(acts []activity.Row, undoing bool) int {
	if undoing {
		for i := len(acts) - 1; i >= 0; i-- {
			if acts[i].State == activity.Done || acts[i].State == activity.Started {
				return acts[i].Seq
			}
		}
		return 0
	}
	for _, a := range acts {
		if a.State != activity.Done && a.State != activity.Skipped && a.State != activity.Undone {
			return a.Seq
		}
	}
	if len(acts) > 0 {
		return acts[len(acts)-1].Seq
	}
	return 0
}
