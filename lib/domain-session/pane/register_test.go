package pane

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/sqlite"
)

var (
	paneP1 = qidtest.ID[qid.Pane](1)
	task1  = qidtest.ID[qid.Task](1).Qid()
	task2  = qidtest.ID[qid.Task](2).Qid()
)

// open opens the database at path.
func open(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// newSession records a session.
func newSession(t *testing.T, st *sqlite.Store, id qid.Qid, tmuxName string) {
	t.Helper()
	if _, err := session.Create(st.DB, id, tmuxName); err != nil {
		t.Fatal(err)
	}
}

// row reads a pane's session, creation time and place.
func row(t *testing.T, st *sqlite.Store, id ID) (sessionID qid.Qid, createdAt time.Time, tmuxPane, window string) {
	t.Helper()
	var at string
	if err := st.DB.QueryRow(`SELECT COALESCE(session_id, ''), COALESCE(created_at, ''), COALESCE(tmux_pane, ''), COALESCE(window, '')
		FROM pane WHERE id = ?`, id).Scan(&sessionID, &at, &tmuxPane, &window); err != nil {
		t.Fatal(err)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		t.Fatalf("pane %s's created_at %q: %v", id, at, err)
	}
	return sessionID, createdAt, tmuxPane, window
}

func TestRegisterRecordsThePanesSessionAndCreationTime(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")

	before := time.Now()
	if err := Register(st, Pane{ID: paneP1, SessionID: task1, TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	after := time.Now()

	sessionID, createdAt, _, _ := row(t, st, paneP1)
	if sessionID != task1 {
		t.Errorf("session_id = %q, want s1", sessionID)
	}
	if createdAt.Before(before) || createdAt.After(after) {
		t.Errorf("created_at = %v, want between %v and %v", createdAt, before, after)
	}
}

func TestRegisterRefusesAnIDThatIsntAQid(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	for _, id := range []ID{"abcd1234", ID(task1)} {
		err := Register(st, Pane{ID: id, SessionID: task1, TmuxPane: "%1", Window: "@1"})
		want := fmt.Sprintf("pane id %q is not a qid", id)
		if err == nil || err.Error() != want {
			t.Errorf("Register(%s) = %v, want %q", id, err, want)
		}
	}
	var display string
	if err := Register(st, Pane{ID: paneP1, SessionID: task1, TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow("SELECT display_id FROM pane WHERE id = ?", paneP1).Scan(&display); err != nil || display != qid.Qid(paneP1).DisplayID() {
		t.Errorf("display_id = %q, %v; want %q", display, err, qid.Qid(paneP1).DisplayID())
	}
}

func TestRegisteringAgainKeepsTheSessionAndCreationTime(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	newSession(t, st, task2, "other")

	if err := Register(st, Pane{ID: paneP1, SessionID: task1, TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	_, first, _, _ := row(t, st, paneP1)
	time.Sleep(2 * time.Millisecond)
	if err := Register(st, Pane{ID: paneP1, SessionID: task2, TmuxPane: "%7", Window: "@3"}); err != nil {
		t.Fatal(err)
	}

	sessionID, createdAt, tmuxPane, window := row(t, st, paneP1)
	if sessionID != task1 || !createdAt.Equal(first) {
		t.Errorf("after registering again: session %q created %v, want s1 created %v", sessionID, createdAt, first)
	}
	if tmuxPane != "%7" || window != "@3" {
		t.Errorf("after registering again: at %s in %s, want %%7 in @3", tmuxPane, window)
	}
}

// Two hooks register the same new pane at once, each from its own process
// with its own connection.
func TestTwoRegistrationsOfOnePaneAtOnceLeaveOneRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wisp.db")
	stores := []*sqlite.Store{open(t, path), open(t, path)}
	newSession(t, stores[0], task1, "feat")

	const rounds = 20
	for i := range rounds {
		id := qidtest.ID[qid.Pane](uint64(i + 1))
		start := make(chan struct{})
		errs := make([]error, len(stores))
		var wg sync.WaitGroup
		for n, st := range stores {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[n] = Register(st, Pane{ID: id, SessionID: task1, TmuxPane: fmt.Sprintf("%%%d", n), Window: "@1"})
			}()
		}
		close(start)
		wg.Wait()
		for n, err := range errs {
			if err != nil {
				t.Fatalf("round %d, store %d: %v", i, n, err)
			}
		}
	}

	rows, err := stores[0].DB.Query(`SELECT id, COUNT(*), COUNT(DISTINCT created_at), COALESCE(MIN(session_id), '')
		FROM pane GROUP BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id, sessionID string
		var n, createdAts int
		if err := rows.Scan(&id, &n, &createdAts, &sessionID); err != nil {
			t.Fatal(err)
		}
		if n != 1 || createdAts != 1 || qid.Qid(sessionID) != task1 {
			t.Errorf("pane %s: %d rows, %d creation times, session %q; want one row created once in s1", id, n, createdAts, sessionID)
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen != rounds {
		t.Errorf("%d panes, want %d", seen, rounds)
	}
}

// A tmux tag set before migration 16 holds a pane's display id.
func TestByDisplayIDFindsThePane(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	if err := Register(st, Pane{ID: paneP1, SessionID: task1}); err != nil {
		t.Fatal(err)
	}
	got, err := ByDisplayID(st.DB, qid.Qid(paneP1).DisplayID())
	if err != nil || got != paneP1 {
		t.Errorf("ByDisplayID = %q, %v; want %s", got, err, paneP1)
	}
	if got, err := ByDisplayID(st.DB, "zzzzzzzz"); err != nil || got != "" {
		t.Errorf("ByDisplayID of no pane = %q, %v; want none", got, err)
	}
}

func TestSessionNameOfAPane(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	newSession(t, st, task2, "other")
	if err := Register(st, Pane{ID: paneP1, SessionID: task2}); err != nil {
		t.Fatal(err)
	}
	if got, err := SessionName(st.DB, paneP1); err != nil || got != "other" {
		t.Errorf("SessionName of a pane in session other = %q, %v; want %q", got, err, "other")
	}
	unknown := qidtest.ID[qid.Pane](99)
	if got, err := SessionName(st.DB, unknown); err != nil || got != "" {
		t.Errorf("SessionName of an unknown pane = %q, %v; want none", got, err)
	}
}
