package pane

import (
	"path/filepath"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

func TestCodecPaneRoundTrips(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	full := Pane{ID: qidtest.ID[qid.Pane](1), SessionID: task1, TmuxPane: "%3", Window: "@2"}
	null := Pane{ID: qidtest.ID[qid.Pane](2), SessionID: task1} // no tmux pane, no window: both NULL
	for _, p := range []Pane{full, null} {
		if err := Insert(st.DB, p); err != nil {
			t.Fatal(err)
		}
		got, err := Get(st.DB, p.ID)
		if err != nil || got != p {
			t.Errorf("Get after Insert of %+v = %+v, %v", p, got, err)
		}
	}
	var tmuxPane *string
	if err := st.DB.QueryRow("SELECT tmux_pane FROM pane WHERE id = ?", string(null.ID)).Scan(&tmuxPane); err != nil || tmuxPane != nil {
		t.Errorf("an empty tmux pane is stored as %v, %v; want NULL", tmuxPane, err)
	}
	if got, err := Get(st.DB, qidtest.ID[qid.Pane](9)); err != nil || got != (Pane{}) {
		t.Errorf("Get of no pane = %+v, %v; want the zero Pane", got, err)
	}
}

func TestPlaceAndForget(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	p := Pane{ID: paneP1, SessionID: task1, TmuxPane: "%1", Window: "@1"}
	if err := Insert(st.DB, p); err != nil {
		t.Fatal(err)
	}
	if err := Place(st.DB, p.ID, "", "@4"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st.DB, p.ID); got.TmuxPane != "%1" || got.Window != "@4" {
		t.Errorf("after Place with no tmux pane: %+v, want %%1 in @4", got)
	}
	if err := Forget(st, p.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st.DB, p.ID); got.TmuxPane != "" || got.Window != "@4" {
		t.Errorf("after Forget: %+v, want no tmux pane, window kept", got)
	}
}
