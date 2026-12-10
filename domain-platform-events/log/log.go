// Package log is wisp's event log: what happened to each task, when, and
// who did it. Rows are never deleted with the task they're about (there are
// no foreign keys to rows remove deletes), so the log outlives it.
package log

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"wisp/common/timefmt"
)

// Actor is who did something: Kind "user" or "agent", with the task and
// pane (@ws_pane) the command ran from, when it ran in a wisp pane.
type Actor struct{ Kind, Task, Pane string }

// Actor kinds.
const (
	User  = "user"
	Agent = "agent"
)

// Event is one thing that happened to a task. Task is its name at the
// time; TaskID ties together a task's events across renames. Repo is the
// repo's short name (backend), for events about one worktree.
type Event struct {
	At                       time.Time
	Kind, Task, TaskID, Repo string
	Actor                    Actor
	Detail                   map[string]any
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
	HookBlocked     = "hook_blocked"   // a repo's hook blocked an agent's tool call
	RouterError     = "router_error"   // the hook router failed and let a call through; the task may be unknown
	Migrated        = "migrated"       // wisp migrate moved it into tasks_dir
)

// Execer is what Record writes through: the database, or a transaction
// the event belongs to.
type Execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// Queryer is what Find reads through: the database, or a transaction.
type Queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// Record adds an event to the log, stamped now when At is zero. Every
// event needs a task but router_error, which can come before the router
// knows one. Writing through a transaction makes the event part of the
// change it records.
func Record(db Execer, e Event) error {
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
		detail = sql.NullString{String: string(b), Valid: true}
	}
	_, err := db.Exec(`INSERT INTO events
		(at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		timefmt.Stamp(e.At), e.Kind, e.Task, nullIfEmpty(e.TaskID), nullIfEmpty(e.Repo),
		e.Actor.Kind, nullIfEmpty(e.Actor.Task), nullIfEmpty(e.Actor.Pane), detail)
	return err
}

// Find lists events, newest first. An empty kind, task or repo matches
// any.
func Find(db Queryer, kind, task, repo string) ([]Event, error) {
	rows, err := db.Query(`SELECT at, kind, task, COALESCE(task_id, ''), COALESCE(repo, ''),
		actor, COALESCE(actor_task, ''), COALESCE(actor_pane, ''), detail
		FROM events
		WHERE (? = '' OR kind = ?) AND (? = '' OR task = ?) AND (? = '' OR repo = ?)
		ORDER BY at DESC, id DESC`, kind, kind, task, task, repo, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at string
		var detail sql.NullString
		if err := rows.Scan(&at, &e.Kind, &e.Task, &e.TaskID, &e.Repo,
			&e.Actor.Kind, &e.Actor.Task, &e.Actor.Pane, &detail); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(time.RFC3339Nano, at)
		if detail.Valid {
			if err := json.Unmarshal([]byte(detail.String), &e.Detail); err != nil {
				return nil, fmt.Errorf("a %s event's detail: %v", e.Kind, err)
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
