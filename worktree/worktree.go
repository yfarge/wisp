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

// Create creates a git worktree at path. If branchName already exists as a
// branch, it checks it out. Otherwise, creates a new branch with -b.
// baseRef is the starting point (empty string = HEAD).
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
	} else if baseRef != "" {
		cmd = git("worktree", "add", "-b", branchName, path, baseRef)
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
