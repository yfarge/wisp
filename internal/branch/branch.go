package branch

import (
	"os"
	"os/exec"
)

func Exists(name string) bool {
	cmd := exec.Command("git", "rev-parse", "--verify", name)
	return cmd.Run() == nil
}

func IsMerged(name string) bool {
	cmd := exec.Command("git", "merge-base", "--is-ancestor", name, "origin/HEAD")
	return cmd.Run() == nil
}

func Delete(name string) error {
	cmd := exec.Command("git", "branch", "-D", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func Create(name string, baseRef string) error {
	if Exists(name) {
		return nil
	}

	args := []string{"branch", name}
	if baseRef != "" {
		args = append(args, baseRef)
	}

	cmd := exec.Command("git", args...)
	return cmd.Run()
}
