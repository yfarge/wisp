package session

import (
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-session/session/internal/db"
)

func TestCodecSessionRoundTrips(t *testing.T) {
	st := testStore(t)
	for i, s := range []Session{
		{ID: task1, Key: task1, Name: "a", Stopped: true, LastWindow: "claude"},
		{ID: qidtest.ID[qid.Task](2).Qid(), Key: qidtest.ID[qid.Task](2).Qid(), Name: "b"}, // NULL last_window
	} {
		if _, err := Create(st.DB, s.Key, s.Name); err != nil {
			t.Fatal(err)
		}
		if s.Stopped {
			if err := SetStopped(st.DB, s.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		if s.LastWindow != "" {
			if _, err := st.DB.Exec("UPDATE session SET last_window = ? WHERE id = ?", s.LastWindow, string(s.ID)); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := db.New(st.DB).ListSessions(background)
		if err != nil {
			t.Fatal(err)
		}
		if got := fromRow(rows[i]); got != s {
			t.Errorf("round trip of %+v = %+v", s, got)
		}
		if got, err := Get(st, s.ID); err != nil || got != s {
			t.Errorf("Get(%s) = %+v, %v; want %+v", s.ID, got, err, s)
		}
	}
}
