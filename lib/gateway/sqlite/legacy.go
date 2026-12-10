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
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("wisp_legacy_qid", 3, legacyQid)
	sqlite.MustRegisterDeterministicScalarFunction("wisp_display_id", 1, displayID)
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
