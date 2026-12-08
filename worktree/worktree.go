// worktree/worktree.go
package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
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
func CreateIn(repoDir, path, branchName, baseRef string) error {
	if Exists(path) {
		return nil
	}
	git := func(args ...string) *exec.Cmd {
		if repoDir != "" {
			args = append([]string{"-C", repoDir}, args...)
		}
		return exec.Command("git", args...)
	}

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
