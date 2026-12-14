package sqlite

import (
	"database/sql/driver"
	"fmt"
	"time"

	"modernc.org/sqlite"

	"wisp/lib/common/qid"
)

// Migration 16 calls these two functions to turn each old 8-character id
// into a qid. It stores what they return, so their output must never
// change: a database migrated by one build must hold the same ids as one
// migrated by the next. Their Go halves, qid.FromLegacy and
// qid.Qid.DisplayID, are pinned by golden tests in both packages.
//
//   - wisp_legacy_qid(entity, id, at): qid.FromLegacy, with at parsed as
//     RFC 3339 with nanoseconds. Its error fails the statement, and so the
//     migration.
//   - wisp_display_id(qid): the qid's display id. A value that isn't a qid
//     fails the statement.
//
// Migration 22 calls a third, wisp_event_qid(seq, at), for each old event's
// id: qid.FromSeq of the event entity, pinned by its own golden test. It
// never fails a row: an at that isn't RFC 3339 text uses the Unix epoch.
//
// Migration 23 calls a fourth, wisp_seq_qid(entity, seq, at), for each old
// setup run's id: qid.FromEntitySeq, pinned by its own golden test. It is
// wisp_event_qid for any entity, and dates an at that isn't RFC 3339 text
// at the Unix epoch the same way. An entity that isn't an entity name, or
// a seq that isn't an integer, fails the statement.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("wisp_legacy_qid", 3, legacyQid)
	sqlite.MustRegisterDeterministicScalarFunction("wisp_display_id", 1, displayID)
	sqlite.MustRegisterDeterministicScalarFunction("wisp_event_qid", 2, eventQid)
	sqlite.MustRegisterDeterministicScalarFunction("wisp_seq_qid", 3, seqQid)
}

func seqQid(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	entity, ok1 := args[0].(string)
	seq, ok2 := args[1].(int64)
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("wisp_seq_qid(%v, %v, %v): the entity must be text and the seq an integer", args[0], args[1], args[2])
	}
	stamp, _ := args[2].(string)
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		at = time.Unix(0, 0)
	}
	q, err := qid.FromEntitySeq(entity, seq, at)
	if err != nil {
		return nil, err
	}
	return string(q), nil
}

func eventQid(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	// An event's old id is its INTEGER PRIMARY KEY, so always an integer.
	seq, ok := args[0].(int64)
	if !ok {
		return nil, fmt.Errorf("wisp_event_qid(%v, %v): the seq must be an integer", args[0], args[1])
	}
	stamp, _ := args[1].(string)
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		at = time.Unix(0, 0)
	}
	return string(qid.FromSeq[qid.Event](seq, at)), nil
}

func legacyQid(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	entity, ok1 := args[0].(string)
	id, ok2 := args[1].(string)
	stamp, ok3 := args[2].(string)
	if !ok1 || !ok2 || !ok3 {
		return nil, fmt.Errorf("wisp_legacy_qid(%v, %v, %v): each argument must be text", args[0], args[1], args[2])
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return nil, fmt.Errorf("the time of %s %q: %w", entity, id, err)
	}
	q, err := qid.FromLegacy(entity, id, at)
	if err != nil {
		return nil, err
	}
	return string(q), nil
}

func displayID(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	s, ok := args[0].(string)
	if !ok {
		return nil, fmt.Errorf("wisp_display_id(%v): the argument must be text", args[0])
	}
	q, err := qid.Parse(s)
	if err != nil {
		return nil, err
	}
	return q.DisplayID(), nil
}
