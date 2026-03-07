package worktree

import (
	"os"
	"os/exec"
)

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func Create(path string, branch string) error {
	if Exists(path) {
		return nil
	}

	cmd := exec.Command("git", "worktree", "add", path, branch)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func Remove(path string) error {
	if !Exists(path) {
		return nil
	}

	cmd := exec.Command("git", "worktree", "remove", "--force", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
