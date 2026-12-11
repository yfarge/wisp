package sqlite

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var updateSchemaFile = flag.Bool("update", false, "rewrite schema.sql from the migrations")

const schemaFileHeader = "-- Generated from the migrations in schema.go by: " +
	"go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update. Do not edit.\n\n"

// schemaDump is the schema a fresh database has after every migration: the
// tables, then the indexes, views and triggers, each sorted by name. The runner's own tables are
// left out. sqlc reads the result.
func schemaDump(t *testing.T) string {
	t.Helper()
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT sql FROM sqlite_master
		WHERE type IN ('table', 'index', 'view', 'trigger') AND sql IS NOT NULL
		AND name NOT IN ('migration', 'migrations')
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 WHEN 'view' THEN 2 ELSE 3 END, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString(schemaFileHeader)
	for rows.Next() {
		var stmt string
		if err := rows.Scan(&stmt); err != nil {
			t.Fatal(err)
		}
		b.WriteString(stmt + ";\n\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestSchemaFileIsCurrent(t *testing.T) {
	want := schemaDump(t)
	if *updateSchemaFile {
		if err := os.WriteFile("schema.sql", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatalf("schema.sql: %v\nrun go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update", err)
	}
	if string(got) != want {
		t.Error("schema.sql is stale: run go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update, then mise exec -- sqlc generate")
	}
}
