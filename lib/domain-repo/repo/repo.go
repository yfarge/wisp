package repo

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"wisp/lib/gateway/git"
)

// DetectRepoNameIn is the name of the repo the folder dir is in: its main
// checkout's folder name, from the main checkout or any of its worktrees.
// "" is the current folder.
func DetectRepoNameIn(ctx context.Context, dir string) (string, error) {
	repoRoot := MainCheckout(ctx, dir)
	if repoRoot == "" {
		return "", fmt.Errorf("not inside a git repository")
	}
	return filepath.Base(repoRoot), nil
}

// MainCheckout is the repo a worktree belongs to: the folder of its main
// checkout, or "" when path is in no repo.
func MainCheckout(ctx context.Context, path string) string {
	dir, err := git.MainCheckout(ctx, path)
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
