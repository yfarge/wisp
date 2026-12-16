package e2e

import (
	"testing"

	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/sqlite"
)

// A task with no recorded panes has nothing to explain.
func TestExplainATaskWithNoPanesIsNotFound(t *testing.T) {
	w := isolatedWispd(t)
	st, err := sqlite.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addtest.Worktree(t, st, "backend", "A")
	st.Close()
	failsSaying(t, w.home, "no panes recorded for A", "explain", "A")
}
