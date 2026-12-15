package command

import (
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/sqlite"
)

// A task with no recorded panes has nothing to explain.
func TestExplainATaskWithNoPanesIsNotFound(t *testing.T) {
	isolatedState(t)
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	addtest.Worktree(t, st, "backend", "A")
	st.Close()
	codeErr(t, RunExplain([]string{"A"}), errs.NotFound, "no panes recorded for A")
}
