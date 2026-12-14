package repo

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"wisp/lib/gateway/git"
)

// DetectRepoName returns the repository name derived from the git root
// directory basename. Works from both the main repo and worktrees.
func DetectRepoName(ctx context.Context) (string, error) {
	repoRoot := MainCheckout(ctx, "")
	if repoRoot == "" {
		return "", fmt.Errorf("not inside a git repository")
	}
	return filepath.Base(repoRoot), nil
}

// FindMainCheckout is the folder of the main checkout of the repo that path
// (or the current folder, for "") is in, or git's error when it is in none.
func FindMainCheckout(ctx context.Context, path string) (string, error) {
	out, err := git.CommonDir(ctx, path)
	if err != nil {
		return "", err
	}
	return filepath.Dir(strings.TrimSpace(string(out))), nil
}

// MainCheckout is the repo a worktree belongs to: the folder of its main
// checkout, or "" when path is in no repo.
func MainCheckout(ctx context.Context, path string) string {
	dir, err := FindMainCheckout(ctx, path)
	if err != nil {
		return ""
	}
	return dir
}

// Of is a worktree's repo: its origin remote, or with none, its main
// checkout's folder, so two local repos never look like one.
func Of(ctx context.Context, path string) string {
	out, err := git.RemoteURL(ctx, path)
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return MainCheckout(ctx, path)
	}
	return NormalizeRemoteURL(strings.TrimSpace(string(out)))
}
