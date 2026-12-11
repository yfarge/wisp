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
		ID: qidtest.ID[qid.Task](1), Name: "ENG-1", Folder: "/tasks/ENG-1", About: "ship it", Number: 7,
		ParentID: parent, DoneReason: "merged", DoneAt: doneAt,
	}
	everyMigrate := MigrateState{Rebuild: true, Finish: true, Name: "ENG-2"}
	// Every nullable column NULL: no outcome line, no migrate name, no parent,
	// no done mark.
	none := Task{ID: qidtest.ID[qid.Task](2), Name: "ENG-3", Folder: "/tasks/ENG-3"}

	for name, c := range map[string]struct {
		task    Task
		migrate MigrateState
	}{"every column set": {every, everyMigrate}, "every nullable column NULL": {none, MigrateState{}}} {
		want := c.task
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
		// A task never given a migrate name keeps NULL; SetMigrateName("") would
		// write '' (see TestSetMigrateNameStoresAnEmptyNameAsText).
		if c.migrate.Name != "" {
			if err := q.SetMigrateName(background, migrateNameParams(want.ID, c.migrate.Name)); err != nil {
				t.Fatal(err)
			}
		}
		if c.migrate.Rebuild {
			if err := q.SetMigrateRebuild(background, string(want.ID)); err != nil {
				t.Fatal(err)
			}
		}
		if c.migrate.Finish {
			if err := q.MigrateTask(background, db.MigrateTaskParams{Name: want.Name, Folder: want.Folder, ID: string(want.ID)}); err != nil {
				t.Fatal(err)
			}
		}
		if want.Number != 0 {
			if _, err := st.DB.Exec("INSERT INTO port_block (task_id, number, assigned_at) VALUES (?, ?, ?)",
				string(want.ID), want.Number, sqlite.Now()); err != nil {
				t.Fatal(err)
			}
		}

		rows, err := q.TasksWithNumber(background, byIDParams(want.ID))
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: TasksWithNumber = %v, %v; want one row", name, rows, err)
		}
		if got := fromRow(rows[0]); got != want {
			t.Errorf("%s: round trip of %+v = %+v", name, want, got)
		}
		rows, err = q.TasksWithNumber(background, byNameParams(want.Name))
		if err != nil || len(rows) != 1 || fromRow(rows[0]) != want {
			t.Errorf("%s: by name = %+v, %v; want %+v", name, rows, err, want)
		}
		m, err := q.MigrateState(background, string(want.ID))
		if err != nil {
			t.Fatal(err)
		}
		if got := migrateStateFromRow(m); got != c.migrate {
			t.Errorf("%s: migrate state round trip of %+v = %+v", name, c.migrate, got)
		}

		var displayID, stamp string
		var about, migrateName, parentID, doneReason, doneAtText sql.NullString
		if err := st.DB.QueryRow("SELECT display_id, created_at, about, migrate_name, parent_id, done_reason, done_at FROM task WHERE id = ?", string(want.ID)).
			Scan(&displayID, &stamp, &about, &migrateName, &parentID, &doneReason, &doneAtText); err != nil {
			t.Fatal(err)
		}
		if displayID != want.ID.DisplayID() || stamp != sqlite.Stamp(created) {
			t.Errorf("%s: display_id, created_at = %q, %q; want %q, %q", name, displayID, stamp, want.ID.DisplayID(), sqlite.Stamp(created))
		}
		if about.Valid != (want.About != "") || migrateName.Valid != (c.migrate.Name != "") {
			t.Errorf("%s: about, migrate_name = %+v, %+v; want NULL exactly when empty", name, about, migrateName)
		}
		if parentID.Valid != (want.ParentID != "") || doneReason.Valid != (want.DoneReason != "") || doneAtText.Valid != !want.DoneAt.IsZero() {
			t.Errorf("%s: parent_id, done_reason, done_at = %+v, %+v, %+v; want NULL exactly when empty or zero", name, parentID, doneReason, doneAtText)
		}
	}
}
