package restore_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/restore"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// TestRealDatabaseRestorable checks restore after a reboot against a copy of
// a real database: WISP_TEST_DB names a file made with sqlite3's .backup,
// from before migration 13. The named file is only read. The test migrates a
// copy of it in a temporary folder, with a private tmux server (none: the
// socket TestMain pins has no server), and expects restore.Restorable
// to return every session the old task columns call restorable:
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

	// The server restorable sees as current, so the oracle sees the same.
	current, _ := tmux.DisplayMessage("", "#{start_time}")
	want := oldRestorable(t, p, current)
	if len(want) == 0 {
		t.Fatal("the old task columns name no restorable session, so the check proves nothing")
	}

	st, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snaps, _, skipped := restore.Restorable(st)

	var got []string
	for id := range snaps {
		got = append(got, string(id))
	}
	sort.Strings(got)
	t.Logf("old task columns: %d restorable %v", len(want), want)
	t.Logf("Restorable: %d returned %v, %d skipped %v", len(got), got, len(skipped), skipped)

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
		if !slices.Contains(want, id) {
			t.Errorf("Restorable returned %s, which the old columns don't call restorable", id)
		}
	}
	if left != len(skipped) {
		t.Errorf("Restorable left out %d sessions and reported %d skipped", left, len(skipped))
	}
}

// oldRestorable reads the database at p, read-only and before migrating it,
// and returns the ids of the tasks that aren't stopped and whose snapshot is
// from the newest server that isn't current, the tmux server running now
// (empty when none runs), as restore.Restorable finds it.
func oldRestorable(t *testing.T, p, current string) []string {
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
	snaps := map[qid.Qid]snapshot.Snapshot{}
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
		snaps[qid.Qid(id)], stopped[id] = s, stop
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	newest := snapshot.LastDeadServer(snaps, current)
	var ids []string
	for id, s := range snaps {
		if !stopped[string(id)] && s.Server == newest {
			ids = append(ids, string(id))
		}
	}
	sort.Strings(ids)
	return ids
}
