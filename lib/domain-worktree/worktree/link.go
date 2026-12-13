package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"wisp/lib/common/paths"
	"wisp/lib/common/probe"
	"wisp/lib/gateway/git"
)

// A linked worktree and git's record of it point at each other: the
// worktree's .git file names git's folder for it (in the repo's
// .git/worktrees), and that folder's gitdir file names the .git file
// back. A folder moved by hand keeps the first and breaks the second,
// until git worktree repair mends it (Repair).

// admins are the folders the .git file at to may name: under
// worktree.useRelativePaths the name is relative to where the worktree
// is now (to), or was (from).
func admins(from, to string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(to, ".git"))
	if err != nil {
		return nil, err
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return nil, fmt.Errorf("%s names no gitdir", filepath.Join(to, ".git"))
	}
	if filepath.IsAbs(gitdir) {
		return []string{gitdir}, nil
	}
	return []string{filepath.Join(to, gitdir), filepath.Join(from, gitdir)}, nil
}

// registeredAt is the .git file git's folder admin names: where git
// has the worktree, as paths.Real gives it.
func registeredAt(admin string) (string, error) {
	b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(admin, p)
	}
	return paths.Real(p), nil
}

// SameWorktree reports whether the checkout at to is the worktree git
// registered at from: its .git file names git's folder for it, and that
// names from back (git not told of the move yet) or to (repaired).
func SameWorktree(from, to string) bool {
	as, err := admins(from, to)
	if err != nil {
		return false
	}
	for _, admin := range as {
		p, err := registeredAt(admin)
		if err != nil {
			continue
		}
		if p == paths.Real(filepath.Join(from, ".git")) || p == paths.Real(filepath.Join(to, ".git")) {
			return true
		}
	}
	return false
}

// A Move is a git worktree's folder where git has it (From) and where a
// move takes it (To).
type Move struct{ From, To string }

// MovedHere tells whether moves' new places hold the worktrees moved
// there by a run cut short before git or the records followed: Happened
// when each worktree found at its To is the one git knows at its From
// (SameWorktree), and at least one is; NotHappened when one found there
// isn't; Unknown when none is there to check. A To it can't look at is
// an error: it can't tell.
func MovedHere(moves []Move) (probe.Outcome, error) {
	found := false
	for _, mv := range moves {
		there, err := Lexists(mv.To)
		if err != nil {
			return probe.Unknown, err
		}
		if !there {
			continue
		}
		if !SameWorktree(mv.From, mv.To) {
			return probe.NotHappened, nil
		}
		found = true
	}
	if !found {
		return probe.Unknown, nil
	}
	return probe.Happened, nil
}

// LinkedAt is Repair's probe: Happened when git has the worktree at path
// where it is; NotHappened when path holds no linked worktree, or one git
// has elsewhere, which Repair mends; Unknown when a file it reads can't
// be read.
func LinkedAt(path string) probe.Outcome {
	as, err := admins(path, path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return probe.NotHappened
	case err != nil:
		return probe.Unknown
	}
	for _, admin := range as {
		p, err := registeredAt(admin)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return probe.Unknown
		case p == paths.Real(filepath.Join(path, ".git")):
			return probe.Happened
		}
	}
	return probe.NotHappened
}

// repoOf is the main checkout of the repo whose worktree is at to, moved
// there from from: git's folder for the worktree names the repo's .git
// (its commondir), which git itself can't find from to while a relative
// .git file still names it from where the worktree was. "" when neither
// way finds it.
func repoOf(ctx context.Context, from, to string) string {
	as, _ := admins(from, to)
	for _, admin := range as {
		b, err := os.ReadFile(filepath.Join(admin, "commondir"))
		if err != nil {
			continue
		}
		common := strings.TrimSpace(string(b))
		if !filepath.IsAbs(common) {
			common = filepath.Join(admin, common)
		}
		if main := filepath.Dir(filepath.Clean(common)); IsMainCheckout(main) {
			return main
		}
	}
	if out, err := git.CommonDir(ctx, to); err == nil {
		return filepath.Dir(strings.TrimSpace(string(out)))
	}
	return ""
}
