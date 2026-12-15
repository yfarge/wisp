package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/gateway/git/gittest"
)

// remoteWorktree makes a worktree on branch feat of a clone with a remote,
// so a commit in it is on no remote until pushed.
func remoteWorktree(t *testing.T) string {
	t.Helper()
	_, clone, _ := gittest.RemoteRepos(t)
	path := filepath.Join(t.TempDir(), "feat")
	gittest.Run(t, clone, "worktree", "add", "-q", "-b", "feat", path)
	return path
}

func TestUnsavedInCountsChangesAndUnpushedCommits(t *testing.T) {
	path := remoteWorktree(t)
	if u, err := UnsavedIn(context.Background(), path); err != nil || u != (Unsaved{}) {
		t.Errorf("clean: UnsavedIn = %+v, %v; want none", u, err)
	}
	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "one")
	gittest.Run(t, path, "commit", "-q", "--allow-empty", "-m", "two")
	for _, f := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(path, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if u, err := UnsavedIn(context.Background(), path); err != nil || u != (Unsaved{Dirty: 3, Unpushed: 2}) {
		t.Errorf("UnsavedIn = %+v, %v; want 3 dirty, 2 unpushed", u, err)
	}
}
