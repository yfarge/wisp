package worktree

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// remoteRepos makes a bare origin with one commit on main, a clone of it
// (the main checkout), and a second clone, "teammate", that can push to
// origin behind the first one's back.
func remoteRepos(t *testing.T) (dir, clone, teammate string) {
	t.Helper()
	dir = t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	clone, teammate = filepath.Join(dir, "clone"), filepath.Join(dir, "teammate")
	gitIn(t, dir, "init", "--bare", "-b", "main", origin)
	gitIn(t, dir, "clone", "-q", origin, clone)
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, clone, "push", "-q", "-u", "origin", "main")
	gitIn(t, dir, "clone", "-q", origin, teammate)
	return dir, clone, teammate
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCreateBranchesFromTheRemoteWhenTheLocalBranchIsBehind(t *testing.T) {
	dir, clone, teammate := remoteRepos(t)
	gitIn(t, teammate, "commit", "-q", "--allow-empty", "-m", "newer")
	gitIn(t, teammate, "push", "-q", "origin", "main")
	newer := gitIn(t, teammate, "rev-parse", "HEAD")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(clone, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != newer {
		t.Errorf("feat starts at %s, want origin's newer main %s", got, newer)
	}
	// It mustn't track origin/main: git pull would pull main, git push
	// would aim at it.
	if out, err := exec.Command("git", "-C", clone, "config", "branch.feat.merge").Output(); err == nil {
		t.Errorf("feat tracks %s", out)
	}
}

func TestCreateUsesTheLastFetchWhenTheRemoteIsUnreachable(t *testing.T) {
	dir, clone, _ := remoteRepos(t)
	fetched := gitIn(t, clone, "rev-parse", "origin/main")
	gitIn(t, clone, "reset", "-q", "--hard", "HEAD") // main == origin/main
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "local only")
	gitIn(t, clone, "remote", "set-url", "origin", filepath.Join(dir, "gone.git"))

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(clone, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != fetched {
		t.Errorf("feat starts at %s, want the last fetched origin/main %s", got, fetched)
	}
}

func TestCreateUsesARefWithNoRemoteAsItIs(t *testing.T) {
	dir, clone, _ := remoteRepos(t)
	gitIn(t, clone, "switch", "-q", "-c", "local-base")
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "local base")
	want := gitIn(t, clone, "rev-parse", "HEAD")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(clone, wt, "feat", "local-base"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != want {
		t.Errorf("feat starts at %s, want local-base %s", got, want)
	}
}

func TestDeleteMergedBranchDeletesABranchWithNoCommitsOfItsOwn(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	gitIn(t, clone, "branch", "feat", "origin/main")
	// The main checkout is elsewhere, so plain git branch -d would refuse.
	gitIn(t, clone, "switch", "-q", "--orphan", "elsewhere")
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "elsewhere")

	if err := DeleteMergedBranch(clone, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if exec.Command("git", "-C", clone, "rev-parse", "--verify", "-q", "refs/heads/feat").Run() == nil {
		t.Error("feat is still there")
	}
}

func TestDeleteMergedBranchDeletesABranchMergedIntoTheRemote(t *testing.T) {
	_, clone, teammate := remoteRepos(t)
	gitIn(t, clone, "switch", "-q", "-c", "feat")
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "work")
	gitIn(t, clone, "push", "-q", "origin", "feat")
	gitIn(t, clone, "switch", "-q", "main")
	gitIn(t, teammate, "fetch", "-q", "origin", "feat")
	gitIn(t, teammate, "merge", "-q", "--no-ff", "-m", "merge feat", "FETCH_HEAD")
	gitIn(t, teammate, "push", "-q", "origin", "main")
	gitIn(t, clone, "fetch", "-q", "origin")

	if err := DeleteMergedBranch(clone, "feat", "main"); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteMergedBranchKeepsUnmergedWork(t *testing.T) {
	_, clone, _ := remoteRepos(t)
	gitIn(t, clone, "switch", "-q", "-c", "feat")
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "work")
	gitIn(t, clone, "switch", "-q", "main")

	err := DeleteMergedBranch(clone, "feat", "main")
	if err == nil || !strings.Contains(err.Error(), "origin/main") {
		t.Errorf("err = %v, want one naming origin/main", err)
	}
	gitIn(t, clone, "rev-parse", "--verify", "-q", "refs/heads/feat")
}

func TestCreateChecksOutABranchThatOnlyTheRemoteHas(t *testing.T) {
	dir, clone, teammate := remoteRepos(t)
	gitIn(t, teammate, "checkout", "-q", "-b", "review-me")
	gitIn(t, teammate, "commit", "-q", "--allow-empty", "-m", "theirs")
	gitIn(t, teammate, "push", "-q", "origin", "review-me")
	theirs := gitIn(t, teammate, "rev-parse", "HEAD")

	for _, base := range []string{"main", ""} {
		wt := filepath.Join(dir, "wt-"+base)
		if err := CreateIn(clone, wt, "review-me", base); err != nil {
			t.Fatal(err)
		}
		if got := gitIn(t, wt, "rev-parse", "HEAD"); got != theirs {
			t.Errorf("base %q: review-me is at %s, want origin's %s", base, got, theirs)
		}
		if got := gitIn(t, clone, "config", "branch.review-me.merge"); got != "refs/heads/review-me" {
			t.Errorf("base %q: review-me tracks %q, want origin's review-me", base, got)
		}
		gitIn(t, clone, "worktree", "remove", "--force", wt)
		gitIn(t, clone, "branch", "-q", "-D", "review-me")
	}
}

func TestCreateMakesANewBranchWhenTheRemoteDeletedItsCopy(t *testing.T) {
	dir, clone, teammate := remoteRepos(t)
	gitIn(t, teammate, "checkout", "-q", "-b", "old")
	gitIn(t, teammate, "commit", "-q", "--allow-empty", "-m", "merged long ago")
	gitIn(t, teammate, "push", "-q", "origin", "old")
	gitIn(t, clone, "fetch", "-q", "origin") // clone remembers origin/old
	gitIn(t, teammate, "push", "-q", "origin", "--delete", "old")
	main := gitIn(t, clone, "rev-parse", "origin/main")

	wt := filepath.Join(dir, "wt")
	if err := CreateIn(clone, wt, "old", "main"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != main {
		t.Errorf("old is at %s, want a new branch from main %s", got, main)
	}
}
