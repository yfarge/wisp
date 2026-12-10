package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"wisp/gateway/git"
)

// DetectRepoName returns the repository name derived from the git root
// directory basename. Works from both the main repo and worktrees.
func DetectRepoName() (string, error) {
	out, err := git.CommonDir("")
	if err != nil {
		return "", fmt.Errorf("not inside a git repository")
	}
	gitCommonDir := strings.TrimSpace(string(out))
	repoRoot := filepath.Dir(gitCommonDir)
	return filepath.Base(repoRoot), nil
}
