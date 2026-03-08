package config

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// DetectRepoName returns the repository name derived from the git root
// directory basename. Works from both the main repo and worktrees.
func DetectRepoName() (string, error) {
	// --git-common-dir points to the main repo's .git even from worktrees
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository")
	}
	// --git-common-dir returns /path/to/repo/.git — parent is the repo root
	gitCommonDir := strings.TrimSpace(string(out))
	repoRoot := filepath.Dir(gitCommonDir)
	return filepath.Base(repoRoot), nil
}
