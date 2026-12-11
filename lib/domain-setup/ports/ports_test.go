package ports

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-setup/ports/internal/db"
	"wisp/lib/gateway/sqlite"
)

var (
	taskA = qid.Qid(qidtest.ID[qid.Task](1))
	taskB = qid.Qid(qidtest.ID[qid.Task](2))
	taskC = qid.Qid(qidtest.ID[qid.Task](3))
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

func take(t *testing.T, st *sqlite.Store, taskID qid.Qid, now time.Time) int {
	t.Helper()
	n, err := takeIn(st, taskID, now)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// takeIn runs Take in a transaction of its own. It reports errors rather
// than failing the test, so goroutines can call it.
func takeIn(st *sqlite.Store, taskID qid.Qid, now time.Time) (int, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	n, _, err := Take(tx, taskID, now)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// Take says whether it gave the task its number, so whoever took the
// block can give it back.
func TestTakeSaysWhetherItTookTheBlock(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	for _, want := range []bool{true, false} {
		n, took, err := Take(st.DB, taskA, time.Now())
		if err != nil || n != 1 || took != want {
			t.Errorf("Take = %d, %v, %v; want 1, took %v", n, took, err, want)
		}
	}
}

func TestTakeGivesTheLowestFreeNumber(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	now := time.Now()
	if a, b := take(t, st, taskA, now), take(t, st, taskB, now); a != 1 || b != 2 {
		t.Fatalf("numbers = %d, %d, want 1 and 2", a, b)
	}
	if err := Free(st.DB, taskA); err != nil {
		t.Fatal(err)
	}
	if c := take(t, st, taskC, now); c != 1 {
		t.Errorf("after Free of 1, a third task got %d, want 1", c)
	}
}

func TestTakeKeepsATasksNumber(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a := take(t, st, taskA, first)
	take(t, st, taskB, first)
	if again := take(t, st, taskA, first.Add(time.Hour)); again != a {
		t.Errorf("second Take gave %d, want %d", again, a)
	}
	var at string
	if err := st.DB.QueryRow(`SELECT assigned_at FROM port_block WHERE task_id = ?`, string(taskA)).Scan(&at); err != nil {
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

	const rounds = 20
	for i := range rounds {
		start := make(chan struct{})
		got := make([]int, len(stores))
		errs := make([]error, len(stores))
		var wg sync.WaitGroup
		for n, st := range stores {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				got[n], errs[n] = takeIn(st, qid.Qid(qidtest.ID[qid.Task](uint64(n*1000+i+10))), time.Now())
			}()
		}
		close(start)
		wg.Wait()
		for n, err := range errs {
			if err != nil {
				t.Fatalf("round %d, store %d: %v", i, n, err)
			}
		}
		if got[0] == got[1] || got[0] < 1 || got[1] < 1 {
			t.Fatalf("round %d: numbers = %d and %d, want two different ones", i, got[0], got[1])
		}
	}
}

func TestCodecPortBlockRoundTrips(t *testing.T) {
	// port_block has no nullable column, so there is no NULL row to read.
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	at := time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC)
	if _, err := db.New(st.DB).TakePortBlock(background, takeParams(taskA, at)); err != nil {
		t.Fatal(err)
	}
	var id, got string
	var number int
	if err := st.DB.QueryRow(`SELECT task_id, number, assigned_at FROM port_block`).Scan(&id, &number, &got); err != nil {
		t.Fatal(err)
	}
	if id != string(taskA) || number != 1 || got != sqlite.Stamp(at) {
		t.Errorf("row = (%s, %d, %s), want (%s, 1, %s)", id, number, got, taskA, sqlite.Stamp(at))
	}
}

func TestBlockIsTwentyThousandPlusTenTimesTheNumber(t *testing.T) {
	if first, last := Block(3); first != 20030 || last != 20039 {
		t.Errorf("Block(3) = %d, %d, want 20030, 20039", first, last)
	}
}

// taskA and taskB take blocks; taskC never does, so it has no number.
func TestNumbersReadsEveryBlock(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	now := time.Now()
	a, b := take(t, st, taskA, now), take(t, st, taskB, now)

	got, err := Numbers(st.DB)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[taskA] != a || got[taskB] != b {
		t.Errorf("Numbers = %v, want %s: %d and %s: %d only", got, taskA, a, taskB, b)
	}
	if n, ok := got[taskC]; ok {
		t.Errorf("Numbers gives %s, which never took a block, %d", taskC, n)
	}
}

func TestNumberIsZeroWithoutABlock(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "ws.db"))
	a := take(t, st, taskA, time.Now())
	if n, err := Number(st.DB, taskA); err != nil || n != a {
		t.Errorf("Number(taskA) = %d, %v, want %d", n, err, a)
	}
	if n, err := Number(st.DB, taskC); err != nil || n != 0 {
		t.Errorf("Number of a task never set up = %d, %v, want 0", n, err)
	}
}
