package command

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
)

// TestRealDatabaseRestorable checks restore after a reboot against a copy of
// a real database: WISP_TEST_DB names a file made with sqlite3's .backup,
// from before migration 13. The named file is only read. The test migrates a
// copy of it in a temporary folder, with a private tmux server (none, or the empty one WISP_TMUX_SOCKET names), and expects
// restorable to return every session the old task columns call restorable:
// not stopped, and a snapshot from the newest server. A session it leaves
// out must be one it reports as skipped.
func TestRealDatabaseRestorable(t *testing.T) {
	src := os.Getenv("WISP_TEST_DB")
	if src == "" {
		t.Skip("WISP_TEST_DB names no database")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "wisp.db")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("WISP_TMUX_SOCKET") == "" {
		t.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-real-%d", os.Getpid()))
	}

	want := oldRestorable(t, p)

	st, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snaps, _, skipped := restorable(st)

	var got []string
	for id := range snaps {
		got = append(got, id)
	}
	sort.Strings(got)
	t.Logf("old task columns: %d restorable %v", len(want), want)
	t.Logf("restorable: %d returned %v, %d skipped %v", len(got), got, len(skipped), skipped)

	returned := map[string]bool{}
	for _, id := range got {
		returned[id] = true
	}
	left := 0
	for _, id := range want {
		if !returned[id] {
			left++
		}
	}
	for _, id := range got {
		if !contains(want, id) {
			t.Errorf("restorable returned %s, which the old columns don't call restorable", id)
		}
	}
	if left != len(skipped) {
		t.Errorf("restorable left out %d sessions and reported %d skipped", left, len(skipped))
	}
}

func contains(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// oldRestorable reads the database at p, read-only and before migrating it,
// and returns the ids of the tasks that aren't stopped and whose snapshot is
// from the newest server. No tmux server runs, so no server is current.
func oldRestorable(t *testing.T, p string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, stopped, snapshot FROM task WHERE snapshot IS NOT NULL")
	if err != nil {
		t.Fatalf("reading the task columns migration 13 drops (is the copy from before it?): %v", err)
	}
	defer rows.Close()
	stopped := map[string]bool{}
	snaps := map[string]snapshot.Snapshot{}
	for rows.Next() {
		var id, raw string
		var stop bool
		if err := rows.Scan(&id, &stop, &raw); err != nil {
			t.Fatal(err)
		}
		var s snapshot.Snapshot
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Fatal(err)
		}
		snaps[id], stopped[id] = s, stop
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	newest := snapshot.LastDeadServer(snaps, "")
	var ids []string
	for id, s := range snaps {
		if !stopped[id] && s.Server == newest {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
