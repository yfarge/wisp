package task

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

func TestCodecTaskRoundTrips(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	q := db.New(st.DB)
	created := time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC)

	parent := qidtest.ID[qid.Task](9)
	if err := q.InsertTask(background, insertParams(parent, "PARENT", "/tasks/PARENT", created, "")); err != nil {
		t.Fatal(err)
	}
	doneAt := time.Date(2026, 4, 1, 8, 30, 0, 5, time.UTC)

	every := Task{
		ID: qidtest.ID[qid.Task](1), Name: "cache-tab", Folder: "/tasks/cache-tab", About: "ship it",
		ParentID: parent, DoneReason: "merged", DoneAt: doneAt,
	}
	// Every nullable column NULL: no outcome line, no parent, no done mark.
	none := Task{ID: qidtest.ID[qid.Task](2), Name: "move-docs", Folder: "/tasks/move-docs"}

	for name, want := range map[string]Task{"every column set": every, "every nullable column NULL": none} {
		if err := q.InsertTask(background, insertParams(want.ID, want.Name, want.Folder, created, want.ParentID)); err != nil {
			t.Fatal(err)
		}
		if err := q.SetAbout(background, aboutParams(want.ID, want.About)); err != nil {
			t.Fatal(err)
		}
		if want.DoneReason != "" {
			if _, err := q.SetDone(background, doneParams(want.ID, want.DoneReason, want.DoneAt)); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := q.Tasks(background, byIDParams(want.ID))
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: Tasks = %v, %v; want one row", name, rows, err)
		}
		if got := fromRow(rows[0]); got != want {
			t.Errorf("%s: round trip of %+v = %+v", name, want, got)
		}
		rows, err = q.Tasks(background, byNameParams(want.Name))
		if err != nil || len(rows) != 1 || fromRow(rows[0]) != want {
			t.Errorf("%s: by name = %+v, %v; want %+v", name, rows, err, want)
		}
		var displayID, stamp string
		var about, parentID, doneReason, doneAtText sql.NullString
		if err := st.DB.QueryRow("SELECT display_id, created_at, about, parent_id, done_reason, done_at FROM task WHERE id = ?", string(want.ID)).
			Scan(&displayID, &stamp, &about, &parentID, &doneReason, &doneAtText); err != nil {
			t.Fatal(err)
		}
		if displayID != want.ID.DisplayID() || stamp != sqlite.Stamp(created) {
			t.Errorf("%s: display_id, created_at = %q, %q; want %q, %q", name, displayID, stamp, want.ID.DisplayID(), sqlite.Stamp(created))
		}
		if about.Valid != (want.About != "") {
			t.Errorf("%s: about = %+v; want NULL exactly when empty", name, about)
		}
		if parentID.Valid != (want.ParentID != "") || doneReason.Valid != (want.DoneReason != "") || doneAtText.Valid != !want.DoneAt.IsZero() {
			t.Errorf("%s: parent_id, done_reason, done_at = %+v, %+v, %+v; want NULL exactly when empty or zero", name, parentID, doneReason, doneAtText)
		}
	}
}
