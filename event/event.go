// Package event is the old home of the event log, which domain-platform-events
// now owns. It keeps today's API as aliases and wrappers until its callers
// move.
package event

import (
	"wisp/common/actor"
	eventlog "wisp/domain-platform-events/log"
	"wisp/gateway/sqlite"
)

type (
	Actor  = actor.Actor
	Event  = eventlog.Event
	Execer = eventlog.Execer
)

// Actor kinds.
const (
	User  = actor.User
	Agent = actor.Agent
)

// Kinds of events.
const (
	TaskCreated     = eventlog.TaskCreated
	WorktreeAdded   = eventlog.WorktreeAdded
	WorktreeRemoved = eventlog.WorktreeRemoved
	TaskArchived    = eventlog.TaskArchived
	TaskResumed     = eventlog.TaskResumed
	TaskRenamed     = eventlog.TaskRenamed
	TaskRemoved     = eventlog.TaskRemoved
	SetupFinished   = eventlog.SetupFinished
	AboutSet        = eventlog.AboutSet
	HookBlocked     = eventlog.HookBlocked
	RouterError     = eventlog.RouterError
	Migrated        = eventlog.Migrated
)

// Record adds an event to the log.
func Record(st *sqlite.Store, e Event) error { return eventlog.Record(st.DB, e) }

// RecordIn is Record through db, so an event can be part of a transaction.
func RecordIn(db Execer, e Event) error { return eventlog.Record(db, e) }

// Find lists events, newest first.
func Find(st *sqlite.Store, kind, task, repo string) ([]Event, error) {
	return eventlog.Find(st.DB, kind, task, repo)
}
