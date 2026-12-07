package worktree

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Trash moves a worktree (or any folder) into trashDir, for Purge to
// delete later, and makes git forget the worktree, so its branch is free.
// A rename on the same disk is instant, however many files the folder
// holds. It returns where the folder went; on error nothing has moved.
func Trash(path, trashDir, label string, now time.Time) (string, error) {
	admin := adminDir(path)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Join(trashDir, label+"-"+now.Format("20060102-150405"))
	dest := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			break
		}
		dest = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.Rename(path, dest); err != nil {
		return "", err
	}
	if admin != "" {
		os.RemoveAll(admin)
	}
	return dest, nil
}

// adminDir is the worktree's folder in the repo's .git/worktrees, read
// from its .git file, before the worktree moves, and only when that
// folder points back at this worktree: one that belongs to another worktree is never returned.
func adminDir(path string) string {
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "" // not a linked worktree (a folder, or a main checkout)
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(path, admin)
	}
	back, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return ""
	}
	// Compared with symlinks resolved: git records real paths.
	want, err1 := filepath.EvalSymlinks(filepath.Join(path, ".git"))
	got, err2 := filepath.EvalSymlinks(strings.TrimSpace(string(back)))
	if err1 != nil || err2 != nil || want != got {
		return ""
	}
	return admin
}
