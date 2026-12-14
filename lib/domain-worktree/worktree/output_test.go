package worktree

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/stdio"
	"wisp/lib/gateway/git/gittest"
)

// In wispd a run's lines go to its watchers: a fetch that failed says so
// on the run's stderr, and git's own output goes to the run's.
func TestCreateWritesToTheRunsOutput(t *testing.T) {
	dir, clone, _ := gittest.RemoteRepos(t)
	gittest.Run(t, clone, "remote", "set-url", "origin", filepath.Join(dir, "gone.git"))
	var out, errOut bytes.Buffer
	ctx := stdio.WithOutput(context.Background(), &out, &errOut)
	if err := CreateIn(ctx, clone, filepath.Join(dir, "wt"), "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if got := errOut.String(); !strings.Contains(got, "wisp: couldn't fetch origin/main (") ||
		!strings.Contains(got, "branching from origin/main as last fetched") || !strings.Contains(got, "Preparing worktree") {
		t.Errorf("the run's stderr = %q, want the fetch's warning and git's lines", got)
	}
}
