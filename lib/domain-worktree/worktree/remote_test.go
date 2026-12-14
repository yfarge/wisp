package worktree

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/gateway/git/gittest"
)

func TestCreateBranchesFromTheRemoteWhenTheLocalBranchIsBehind(t *testing.T) {
	dir, clone, teammate := gittest.RemoteRepos(t)
	gittest.Run(t, teammate, "commit", "-q", "--allow-empty", "-m", "newer")
	gittest.Run(t, teammate, "push", "-q", "origin", "main")
	newer := gittest.Run(t, teammate, "rev-parse", "HEAD")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(context.Background(), clone, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gittest.Run(t, wt, "rev-parse", "HEAD"); got != newer {
		t.Errorf("feat starts at %s, want origin's newer main %s", got, newer)
	}
	// It mustn't track origin/main: git pull would pull main, git push
	// would aim at it.
	if out, err := gittest.Try(clone, "config", "branch.feat.merge"); err == nil {
		t.Errorf("feat tracks %s", out)
	}
}

func TestCreateUsesTheLastFetchWhenTheRemoteIsUnreachable(t *testing.T) {
	dir, clone, _ := gittest.RemoteRepos(t)
	fetched := gittest.Run(t, clone, "rev-parse", "origin/main")
	gittest.Run(t, clone, "reset", "-q", "--hard", "HEAD") // main == origin/main
	gittest.Run(t, clone, "commit", "-q", "--allow-empty", "-m", "local only")
	gittest.Run(t, clone, "remote", "set-url", "origin", filepath.Join(dir, "gone.git"))

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(context.Background(), clone, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gittest.Run(t, wt, "rev-parse", "HEAD"); got != fetched {
		t.Errorf("feat starts at %s, want the last fetched origin/main %s", got, fetched)
	}
}

func TestCreateUsesARefWithNoRemoteAsItIs(t *testing.T) {
	dir, clone, _ := gittest.RemoteRepos(t)
	gittest.Run(t, clone, "switch", "-q", "-c", "local-base")
	gittest.Run(t, clone, "commit", "-q", "--allow-empty", "-m", "local base")
	want := gittest.Run(t, clone, "rev-parse", "HEAD")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(context.Background(), clone, wt, "feat", "local-base"); err != nil {
		t.Fatal(err)
	}
	if got := gittest.Run(t, wt, "rev-parse", "HEAD"); got != want {
		t.Errorf("feat starts at %s, want local-base %s", got, want)
	}
}

func TestDeleteMergedBranchDeletesABranchWithNoCommitsOfItsOwn(t *testing.T) {
	_, clone, _ := gittest.RemoteRepos(t)
	gittest.Run(t, clone, "branch", "feat", "origin/main")
	// The main checkout is elsewhere, so plain git branch -d would refuse.
	gittest.Run(t, clone, "switch", "-q", "--orphan", "elsewhere")
	gittest.Run(t, clone, "commit", "-q", "--allow-empty", "-m", "elsewhere")

	if err := DeleteMergedBranch(context.Background(), clone, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := gittest.Try(clone, "rev-parse", "--verify", "-q", "refs/heads/feat"); err == nil {
		t.Error("feat is still there")
	}
}

func TestDeleteMergedBranchDeletesABranchMergedIntoTheRemote(t *testing.T) {
	_, clone, teammate := gittest.RemoteRepos(t)
	gittest.Run(t, clone, "switch", "-q", "-c", "feat")
	gittest.Run(t, clone, "commit", "-q", "--allow-empty", "-m", "work")
	gittest.Run(t, clone, "push", "-q", "origin", "feat")
	gittest.Run(t, clone, "switch", "-q", "main")
	gittest.Run(t, teammate, "fetch", "-q", "origin", "feat")
	gittest.Run(t, teammate, "merge", "-q", "--no-ff", "-m", "merge feat", "FETCH_HEAD")
	gittest.Run(t, teammate, "push", "-q", "origin", "main")
	gittest.Run(t, clone, "fetch", "-q", "origin")

	if err := DeleteMergedBranch(context.Background(), clone, "feat", "main"); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteMergedBranchKeepsUnmergedWork(t *testing.T) {
	_, clone, _ := gittest.RemoteRepos(t)
	gittest.Run(t, clone, "switch", "-q", "-c", "feat")
	gittest.Run(t, clone, "commit", "-q", "--allow-empty", "-m", "work")
	gittest.Run(t, clone, "switch", "-q", "main")

	err := DeleteMergedBranch(context.Background(), clone, "feat", "main")
	if err == nil || !strings.Contains(err.Error(), "origin/main") {
		t.Errorf("err = %v, want one naming origin/main", err)
	}
	gittest.Run(t, clone, "rev-parse", "--verify", "-q", "refs/heads/feat")
}

func TestCreateChecksOutABranchThatOnlyTheRemoteHas(t *testing.T) {
	dir, clone, teammate := gittest.RemoteRepos(t)
	gittest.Run(t, teammate, "checkout", "-q", "-b", "review-me")
	gittest.Run(t, teammate, "commit", "-q", "--allow-empty", "-m", "theirs")
	gittest.Run(t, teammate, "push", "-q", "origin", "review-me")
	theirs := gittest.Run(t, teammate, "rev-parse", "HEAD")

	for _, base := range []string{"main", ""} {
		wt := filepath.Join(dir, "wt-"+base)
		if err := CreateIn(context.Background(), clone, wt, "review-me", base); err != nil {
			t.Fatal(err)
		}
		if got := gittest.Run(t, wt, "rev-parse", "HEAD"); got != theirs {
			t.Errorf("base %q: review-me is at %s, want origin's %s", base, got, theirs)
		}
		if got := gittest.Run(t, clone, "config", "branch.review-me.merge"); got != "refs/heads/review-me" {
			t.Errorf("base %q: review-me tracks %q, want origin's review-me", base, got)
		}
		gittest.Run(t, clone, "worktree", "remove", "--force", wt)
		gittest.Run(t, clone, "branch", "-q", "-D", "review-me")
	}
}

func TestCreateMakesANewBranchWhenTheRemoteDeletedItsCopy(t *testing.T) {
	dir, clone, teammate := gittest.RemoteRepos(t)
	gittest.Run(t, teammate, "checkout", "-q", "-b", "old")
	gittest.Run(t, teammate, "commit", "-q", "--allow-empty", "-m", "merged long ago")
	gittest.Run(t, teammate, "push", "-q", "origin", "old")
	gittest.Run(t, clone, "fetch", "-q", "origin") // clone remembers origin/old
	gittest.Run(t, teammate, "push", "-q", "origin", "--delete", "old")
	main := gittest.Run(t, clone, "rev-parse", "origin/main")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(context.Background(), clone, wt, "old", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gittest.Run(t, wt, "rev-parse", "HEAD"); got != main {
		t.Errorf("old is at %s, want a new branch from main %s", got, main)
	}
}
