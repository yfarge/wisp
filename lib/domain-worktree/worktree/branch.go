package worktree

import (
	"context"
	"fmt"
	"strings"
	"time"

	"wisp/lib/common/stdio"
	"wisp/lib/gateway/git"
)

// fetchTimeout bounds the fetch before a new branch, so wisp add doesn't
// hang on a slow or unreachable remote.
const fetchTimeout = 30 * time.Second

// remoteOf is the remote-tracking branch a ref stands for: a local
// branch's upstream (main → origin/main), or origin/<ref> when there's no
// local branch of that name. ok is false for anything else, such as a
// commit, a tag or a local-only branch.
func remoteOf(ctx context.Context, repoDir, ref string) (remote, branch string, ok bool) {
	if git.RefExists(ctx, repoDir, "refs/heads/"+ref) {
		up, err := git.Upstream(ctx, repoDir, ref)
		if err != nil {
			return "", "", false
		}
		remote, branch, ok = strings.Cut(strings.TrimSpace(string(up)), "/")
		return remote, branch, ok
	}
	if git.RefExists(ctx, repoDir, "refs/remotes/origin/"+ref) {
		return "origin", ref, true
	}
	return "", "", false
}

// StartPoint is where a new branch based on ref starts: the remote's copy
// of it, fetched first, since the local branch is often days behind. If
// the fetch fails it's the copy from the last fetch, which is never older
// than the local branch's last pull.
func StartPoint(ctx context.Context, repoDir, ref string) string {
	remote, branch, ok := remoteOf(ctx, repoDir, ref)
	if !ok {
		return ref
	}
	tracking := remote + "/" + branch
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if out, err := git.Fetch(ctx, repoDir, remote, branch); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if msg == "" {
			msg = err.Error()
		}
		fmt.Fprintf(stdio.Stderr(ctx), "wisp: couldn't fetch %s (%s); branching from %s as last fetched\n", tracking, msg, tracking)
	}
	if !git.RefExists(ctx, repoDir, "refs/remotes/"+tracking) {
		return ref
	}
	return tracking
}

// remoteBranch is origin/<name> when origin has a branch of that name,
// fetched first, else "". When the fetch fails for another reason (no
// network), the copy from the last fetch stands; when origin says the
// branch is gone, a leftover copy doesn't.
func remoteBranch(ctx context.Context, repoDir, name string) string {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if out, err := git.Fetch(ctx, repoDir, "origin", name); err != nil && strings.Contains(string(out), "couldn't find remote ref") {
		return ""
	}
	if !git.RefExists(ctx, repoDir, "refs/remotes/origin/"+name) {
		return ""
	}
	return "origin/" + name
}

// DeleteMergedBranch deletes a branch whose commits are all in base (as
// the remote has it or locally), in the branch's own upstream, or in the
// remote's default branch. Unlike git branch -d, it doesn't judge by
// whatever the main checkout has checked out.
func DeleteMergedBranch(ctx context.Context, repoDir, branch, base string) error {
	var into []string
	add := func(ref string) {
		if ref != "" && git.RefExists(ctx, repoDir, ref) {
			into = append(into, ref)
		}
	}
	if up, err := git.Upstream(ctx, repoDir, branch); err == nil {
		add(strings.TrimSpace(string(up)))
	}
	if base != "" {
		if remote, b, ok := remoteOf(ctx, repoDir, base); ok {
			add(remote + "/" + b)
		}
		add(base)
	}
	add("origin/HEAD")
	for _, ref := range into {
		if git.IsAncestor(ctx, repoDir, branch, ref) {
			if out, err := git.DeleteBranch(ctx, repoDir, branch); err != nil {
				msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
				return fmt.Errorf("%s", strings.TrimPrefix(msg, "error: "))
			}
			return nil
		}
	}
	if len(into) == 0 {
		return fmt.Errorf("found no branch to check %s is merged into", branch)
	}
	return fmt.Errorf("%s has commits that aren't in %s", branch, strings.Join(into, " or "))
}
