// Package log is wisp's event log: what happened to each task, when, and
// who did it. Rows are never deleted with the task they're about (there are
// no foreign keys to rows remove deletes), so the log outlives it.
package log

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-events/log/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Actor is who did something; it is common/actor's Actor.
type Actor = actor.Actor

// Actor kinds.
const (
	User  = actor.User
	Agent = actor.Agent
)

// Event is one thing that happened to a task. Task is its name at the
// time; TaskID ties together a task's events across renames. Repo is the
// repo's short name (backend), for events about one worktree. RunID is the
// workflow run it was written in; "" outside a run.
type Event struct {
	At               time.Time
	Kind, Task, Repo string
	TaskID           qid.Qid
	Actor            Actor
	Detail           map[string]any
	RunID            qid.Qid
}

// Kinds of events.
const (
	TaskCreated     = "task_created"
	WorktreeAdded   = "worktree_added"
	WorktreeRemoved = "worktree_removed"
	TaskArchived    = "task_archived"
	TaskResumed     = "task_resumed"
	TaskRenamed     = "task_renamed"   // detail: from, to
	TaskRemoved     = "task_removed"   // its last worktree went
	SetupFinished   = "setup_finished" // detail: exit, seconds
	AboutSet        = "about_set"      // the task's outcome line
	DoneMarked      = "done_marked"    // an agent proposed removing the task; detail: reason
	DoneCleared     = "done_cleared"   // the mark was withdrawn
	HookBlocked     = "hook_blocked"   // a repo's hook blocked an agent's tool call
	RouterError     = "router_error"   // the hook router failed and let a call through; the task may be unknown
	Migrated        = "migrated"       // wisp migrate moved it into tasks_dir
)

// Record adds an event to the log, stamped now when At is zero. Every
// event needs a task but router_error, which can come before the router
// knows one. Writing through a transaction makes the event part of the
// change it records.
func Record(tx sqlite.DBTX, e Event) error {
	switch {
	case e.Kind == "":
		return errors.New("an event needs a kind")
	case e.Task == "" && e.Kind != RouterError:
		// Only the hook router can fail before it knows the task.
		return fmt.Errorf("a %s event needs a task", e.Kind)
	case e.Actor.Kind == "":
		return fmt.Errorf("a %s event needs an actor", e.Kind)
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	var detail sql.NullString
	if e.Detail != nil {
		b, err := json.Marshal(e.Detail)
		if err != nil {
			return fmt.Errorf("a %s event's detail: %v", e.Kind, err)
		}
		detail = sqlite.Value(string(b))
	}
	return db.New(tx).InsertEvent(background, insertParams(e, detail))
}

// runKey is the context key the run's id travels under.
type runKey struct{}

// WithRun returns ctx carrying the id of the workflow run it executes in,
// so RecordIn writes it to the event.
func WithRun(ctx context.Context, id qid.Qid) context.Context {
	return context.WithValue(ctx, runKey{}, id)
}

// RunOf is the run ctx carries; "" outside a run.
func RunOf(ctx context.Context) qid.Qid {
	id, _ := ctx.Value(runKey{}).(qid.Qid)
	return id
}

// RecordIn is Record in tx with the actor from ctx (when e.Actor is
// empty) and the run from ctx (when e.RunID is). An activity writes its
// events this way, so they commit with its checkpoint and name its run
// and caller.
func RecordIn(ctx context.Context, tx sqlite.DBTX, e Event) error {
	if e.Actor.Kind == "" {
		if a, ok := actor.From(ctx); ok {
			e.Actor = a
		}
	}
	if e.RunID == "" {
		e.RunID = RunOf(ctx)
	}
	return Record(tx, e)
}

// Find lists events, newest first. An empty kind, task, repo or taskID
// matches any. taskID finds a task's events under every name it had; task
// matches only the name recorded at the time.
func Find(tx sqlite.DBTX, kind, task, repo string, taskID qid.Qid) ([]Event, error) {
	rows, err := db.New(tx).FindEvents(background, findParams(kind, task, repo, taskID))
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, r := range rows {
		e, err := eventFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}
