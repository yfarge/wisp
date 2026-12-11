// Package qidtest makes qids for tests.
package qidtest

import (
	"fmt"

	"wisp/lib/common/qid"
)

// ID returns a valid qid of entity E whose last 12 hex digits are n.
func ID[E qid.Entity](n uint64) qid.Of[E] {
	var e E
	return qid.Of[E](fmt.Sprintf("qid::%s:00000000-0000-7000-8000-%012x", e.Name(), n))
}
