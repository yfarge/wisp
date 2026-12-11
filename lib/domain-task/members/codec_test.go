package members

import (
	"testing"

	"wisp/lib/domain-task/members/internal/db"
)

// task_member has no nullable column, so one row with every column set is
// the whole round trip.
func TestCodecTaskMemberRoundTrips(t *testing.T) {
	st := testStore(t)
	if err := db.New(st.DB).AddMember(background, addParams(taskA, w1)); err != nil {
		t.Fatal(err)
	}
	rows, err := db.New(st.DB).AllMembers(background)
	if err != nil || len(rows) != 1 {
		t.Fatalf("AllMembers = %v, %v; want one row", rows, err)
	}
	if gotW, gotT := fromRow(rows[0]); gotW != w1 || gotT != taskA {
		t.Errorf("round trip of (%s, %s) = (%s, %s)", w1, taskA, gotW, gotT)
	}
}
