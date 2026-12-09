// worktree/worktree.go
package worktree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsWorktree reports whether path holds a git checkout: a .git file (a
// linked worktree) or folder. An empty leftover folder is not one.
func IsWorktree(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// IsLinked reports whether path is a linked worktree: its .git is a file
// pointing at the repository.
func IsLinked(path string) bool {
	fi, err := os.Lstat(filepath.Join(path, ".git"))
	return err == nil && fi.Mode().IsRegular()
}

// IsMainCheckout reports whether path is a repository's main checkout: its
// .git is the repository itself, with every branch, stash and reflog.
func IsMainCheckout(path string) bool {
	fi, err := os.Lstat(filepath.Join(path, ".git"))
	return err == nil && fi.IsDir()
}

// Create creates a git worktree at path. If branchName already exists as a
// branch, it checks it out; if only origin has it, it checks out origin's,
// tracking it. Otherwise, creates a new branch with -b.
// baseRef is the starting point (empty string = HEAD); a branch with a
// remote copy starts from the remote's, fetched first (see StartPoint).
func Create(path string, branchName string, baseRef string) error {
	return CreateIn("", path, branchName, baseRef)
}

// CreateIn is Create for the repo at repoDir ("" for the current folder).
// It refuses a path that exists: what's there (a worktree on another
// branch, a leftover folder) isn't the new worktree, and recording it as one
// would run setup and hooks in it, and remove would later trash it.
func CreateIn(repoDir, path, branchName, baseRef string) error {
	if Exists(path) {
		return fmt.Errorf("%s already exists; wisp makes a new worktree there and won't take over what's in it", path)
	}
	git := func(args ...string) *exec.Cmd {
		if repoDir != "" {
			args = append([]string{"-C", repoDir}, args...)
		}
		return exec.Command("git", args...)
	}

	ForgetMissing(repoDir, path)

	// Check if a local branch with this name already exists
	branchExists := git("rev-parse", "--verify", "refs/heads/"+branchName).Run() == nil

	var cmd *exec.Cmd
	if branchExists {
		cmd = git("worktree", "add", path, branchName)
	} else if theirs := remoteBranch(repoDir, branchName); theirs != "" {
		// Someone else's branch, or yours from another machine: check it
		// out, not a new branch of the same name that push would reject.
		cmd = git("worktree", "add", "--track", "-b", branchName, path, theirs)
	} else if baseRef != "" {
		// --no-track: a branch started from origin/main mustn't pull or
		// push main.
		cmd = git("worktree", "add", "--no-track", "-b", branchName, path, StartPoint(repoDir, baseRef))
	} else {
		cmd = git("worktree", "add", "-b", branchName, path)
	}

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// ForgetMissing deletes git's registration of a worktree at path whose
// folder is gone (deleted by hand), so a worktree can be made there again
// and its branch is free. Narrower than git worktree prune, which forgets
// every missing one, such as one on a drive that isn't plugged in.
func ForgetMissing(repoDir, path string) {
	if admin := missingRegistration(repoDir, path); admin != "" {
		_ = os.RemoveAll(admin) // best-effort: ForgetMissing has no error to return
	}
}

// MissingBranch is the branch git recorded for a worktree at path whose
// folder is gone: "" when git no longer records the worktree, or it was on
// no branch. Read it before ForgetMissing.
func MissingBranch(repoDir, path string) string {
	admin := missingRegistration(repoDir, path)
	if admin == "" {
		return ""
	}
	head, err := os.ReadFile(filepath.Join(admin, "HEAD"))
	if err != nil {
		return ""
	}
	branch, onBranch := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: refs/heads/")
	if !onBranch {
		return "" // detached
	}
	return branch
}

// missingRegistration is the repo's admin folder (.git/worktrees/<id>) for
// a worktree at path whose .git is gone, or "". A locked one is left out:
// git keeps it on purpose.
func missingRegistration(repoDir, path string) string {
	args := []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}
	if repoDir != "" {
		args = append([]string{"-C", repoDir}, args...)
	}
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	want := map[string]bool{filepath.Join(path, ".git"): true}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		want[filepath.Join(parent, filepath.Base(path), ".git")] = true // git records real paths
	}
	admins, _ := filepath.Glob(filepath.Join(strings.TrimSpace(string(out)), "worktrees", "*"))
	for _, admin := range admins {
		b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		if err != nil || Exists(filepath.Join(admin, "locked")) {
			continue
		}
		recorded := strings.TrimSpace(string(b))
		if !filepath.IsAbs(recorded) {
			recorded = filepath.Join(admin, recorded)
		}
		if want[filepath.Clean(recorded)] && !Exists(recorded) {
			return admin
		}
	}
	return ""
}

// Remove removes a git worktree. Uses -C to operate from the worktree path
// itself, so git can resolve the parent repo without relying on the caller's
// cwd being inside a git repo.
func Remove(path string) error {
	if !Exists(path) {
		return nil
	}
	cmd := exec.Command("git", "-C", path, "worktree", "remove", "--force", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
