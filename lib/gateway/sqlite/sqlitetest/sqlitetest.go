// Package sqlitetest holds test helpers for packages that open wisp's
// database.
package sqlitetest

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	_ "modernc.org/sqlite" // the "sqlite" driver
)

// At19 makes path a database at migration 19, an older build's schema,
// from the sqlite package's testdata/wisp-at-19.sql. Its folder must exist.
func At19(t testing.TB, path string) {
	t.Helper()
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("sqlitetest: no source path for the fixture")
	}
	fixture, err := os.ReadFile(filepath.Join(filepath.Dir(here), "..", "testdata", "wisp-at-19.sql"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(fixture)); err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
}
