package ports

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"wisp/lib/gateway/sqlite"
)

func open(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func take(t *testing.T, st *sqlite.Store, taskID string, now time.Time) int {
	t.Helper()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	n, err := Take(tx, taskID, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTakeGivesTheLowestFreeNumber(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	now := time.Now()
	if a, b := take(t, st, "a", now), take(t, st, "b", now); a != 1 || b != 2 {
		t.Fatalf("numbers = %d, %d, want 1 and 2", a, b)
	}
	if err := Free(st.DB, "a"); err != nil {
		t.Fatal(err)
	}
	if c := take(t, st, "c", now); c != 1 {
		t.Errorf("after Free of 1, a third task got %d, want 1", c)
	}
}

func TestTakeKeepsATasksNumber(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a := take(t, st, "a", first)
	take(t, st, "b", first)
	if again := take(t, st, "a", first.Add(time.Hour)); again != a {
		t.Errorf("second Take gave %d, want %d", again, a)
	}
	var at string
	if err := st.DB.QueryRow(`SELECT assigned_at FROM port_block WHERE task_id = 'a'`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := sqlite.Stamp(first); at != want {
		t.Errorf("assigned_at = %q, want the first Take's %q", at, want)
	}
}

func TestFreeWithoutABlockIsFine(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	if err := Free(st.DB, "never-set-up"); err != nil {
		t.Errorf("Free of a task with no block: %v", err)
	}
}

func TestTwoTakesAtOnceGetDifferentNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ws.db")
	stores := []*sqlite.Store{open(t, path), open(t, path)}
	got := make([]int, len(stores))
	var wg sync.WaitGroup
	for i, st := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = take(t, st, []string{"a", "b"}[i], time.Now())
		}()
	}
	wg.Wait()
	if got[0] == got[1] || got[0] < 1 || got[1] < 1 {
		t.Errorf("numbers = %d and %d, want two different ones", got[0], got[1])
	}
}
