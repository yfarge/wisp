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

// An empty migrate name is a value, not "no name": SetMigrateName stores ”
// (not NULL), as it did before sqlc.
func TestSetMigrateNameStoresAnEmptyNameAsText(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id := qidtest.ID[qid.Task](1)
	if err := db.New(st.DB).InsertTask(background, insertParams(id, "ENG-1", "/tasks/ENG-1", time.Now(), "")); err != nil {
		t.Fatal(err)
	}
	if err := SetMigrateName(st, id, ""); err != nil {
		t.Fatal(err)
	}
	var name sql.NullString
	if err := st.DB.QueryRow(`SELECT migrate_name FROM task WHERE id = ?`, string(id)).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !name.Valid || name.String != "" {
		t.Errorf("migrate_name after SetMigrateName(\"\") = %+v, want '' (not NULL)", name)
	}
	if got, err := GetMigrateState(st, id); err != nil || got.Name != "" {
		t.Errorf("GetMigrateState = %+v, %v; want an empty name", got, err)
	}
}
