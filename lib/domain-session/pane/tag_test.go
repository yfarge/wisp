package pane

import (
	"path/filepath"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

// A pane's @ws_pane holds its qid, or a display id when it was set before
// migration 16. A tag that names no row is no pane: ResolveTag never
// re-tags.
func TestResolveTagReadsQidsAndOldDisplayIDs(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "wisp.db"))
	newSession(t, st, task1, "feat")
	if err := Register(st, Pane{ID: paneP1, SessionID: task1, TmuxPane: "%1"}); err != nil {
		t.Fatal(err)
	}
	unrecorded := qidtest.ID[qid.Pane](2)
	for _, c := range []struct{ name, tag, want string }{
		{"untagged", "", ""},
		{"a qid", string(paneP1), string(paneP1)},
		{"a qid with no row", string(unrecorded), string(unrecorded)},
		{"a display id", paneP1.DisplayID(), string(paneP1)},
		{"a display id with no row", unrecorded.DisplayID(), ""},
	} {
		got, err := ResolveTag(st.DB, c.tag)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: ResolveTag(%q) = %q, %v; want %q", c.name, c.tag, got, err, c.want)
		}
	}
}
