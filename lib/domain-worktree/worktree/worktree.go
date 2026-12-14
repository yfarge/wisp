// worktree/worktree.go
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/lib/gateway/git"
)

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Lexists reports whether anything is at path, without following a link
// there; an error is one that leaves it unknown.
func Lexists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// IsWorktree reports whether path holds a git checkout: a .git file (a
// linked worktree) or folder. An empty leftover folder is not one.
func IsWorktree(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// IsLinked reports whether path is a linked worktree: its .git is a file
// pointing at the repository. A .git it can't look at counts as none; a
// probe asks Linked, which says so.
func IsLinked(path string) bool {
	linked, _ := Linked(path)
	return linked
}

// Linked is IsLinked with its error: a .git it can't look at, as in a
// folder it may not search, is an error, never "not linked". Nothing at
// path, or a file there, is no worktree.
func Linked(path string) (bool, error) {
	fi, err := os.Lstat(filepath.Join(path, ".git"))
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, err
	}
	return fi.Mode().IsRegular(), nil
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
// git runs as ctx's run does, and writes to its output (package stdio).
func Create(ctx context.Context, path string, branchName string, baseRef string) error {
	return CreateIn(ctx, "", path, branchName, baseRef)
}

// CreateIn is Create for the repo at repoDir ("" for the current folder).
// It refuses a path that exists: what's there (a worktree on another
// branch, a leftover folder) isn't the new worktree, and recording it as one
// would run setup and hooks in it, and remove would later trash it.
func CreateIn(ctx context.Context, repoDir, path, branchName, baseRef string) error {
	if Exists(path) {
		return fmt.Errorf("%s already exists; wisp makes a new worktree there and won't take over what's in it", path)
	}
	ForgetMissing(ctx, repoDir, path)

	// Check if a local branch with this name already exists
	if git.LocalBranchExists(ctx, repoDir, branchName) {
		return git.WorktreeAddExisting(ctx, repoDir, path, branchName)
	}
	if theirs := remoteBranch(ctx, repoDir, branchName); theirs != "" {
		// Someone else's branch, or yours from another machine: check it
		// out, not a new branch of the same name that push would reject.
		return git.WorktreeAddTracking(ctx, repoDir, path, branchName, theirs)
	}
	if baseRef != "" {
		// --no-track: a branch started from origin/main mustn't pull or
		// push main.
		return git.WorktreeAddUntracked(ctx, repoDir, path, branchName, StartPoint(ctx, repoDir, baseRef))
	}
	return git.WorktreeAddNew(ctx, repoDir, path, branchName)
}

// ForgetMissing deletes git's registration of a worktree at path whose
// folder is gone (deleted by hand), so a worktree can be made there again
// and its branch is free. Narrower than git worktree prune, which forgets
// every missing one, such as one on a drive that isn't plugged in.
func ForgetMissing(ctx context.Context, repoDir, path string) {
	if admin := missingRegistration(ctx, repoDir, path); admin != "" {
		_ = os.RemoveAll(admin) // best-effort: ForgetMissing has no error to return
	}
}

// MissingBranch is the branch git recorded for a worktree at path whose
// folder is gone: "" when git no longer records the worktree, or it was on
// no branch. Read it before ForgetMissing.
func MissingBranch(ctx context.Context, repoDir, path string) string {
	admin := missingRegistration(ctx, repoDir, path)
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
func missingRegistration(ctx context.Context, repoDir, path string) string {
	out, err := git.CommonDir(ctx, repoDir)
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
func Remove(ctx context.Context, path string) error {
	if !Exists(path) {
		return nil
	}
	return git.WorktreeRemove(ctx, path)
}

// Branch reads a worktree's current branch from its files, without git:
// "" when it can't, the commit's first 8 characters on a detached HEAD.
func Branch(path string) string {
	gitPath := filepath.Join(path, ".git")
	dir := gitPath
	if data, err := os.ReadFile(gitPath); err == nil {
		if d, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: "); ok {
			dir = d
			if !filepath.IsAbs(dir) { // worktree.useRelativePaths
				dir = filepath.Join(path, dir)
			}
		}
	}
	head, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return ""
	}
	h := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(h, "ref: refs/heads/"); ok {
		return ref
	}
	if len(h) > 8 {
		return h[:8] // detached
	}
	return h
}

// LastCommit is when a worktree's HEAD was committed; zero when unknown.
// It runs git each time; callers that ask often cache it.
func LastCommit(ctx context.Context, path string) time.Time {
	out, err := git.LastCommitUnix(ctx, path)
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}
