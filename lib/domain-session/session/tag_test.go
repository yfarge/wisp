package session

import (
	"testing"

	"wisp/lib/common/qid"
)

// A session's @ws_session holds its id, its task's qid, or the task's
// display id when it was set before migration 16. A display id that names
// no session is none.
func TestResolveTagReadsQidsAndOldDisplayIDs(t *testing.T) {
	st := testStore(t)
	if _, err := Create(st.DB, task1, "feat"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, tag string
		want      qid.Qid
	}{
		{"untagged", "", ""},
		{"a qid", string(task1), task1},
		{"a qid with no row", string(task2), task2},
		{"a display id", task1.DisplayID(), task1},
		{"a display id with no row", task2.DisplayID(), ""},
	} {
		got, err := ResolveTag(st.DB, c.tag)
		if err != nil || got != c.want {
			t.Errorf("%s: ResolveTag(%q) = %q, %v; want %q", c.name, c.tag, got, err, c.want)
		}
	}
}
