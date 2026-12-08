package worktree

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// fetchTimeout bounds the fetch before a new branch, so wisp add doesn't
// hang on a slow or unreachable remote.
const fetchTimeout = 30 * time.Second

func gitOut(repoDir string, args ...string) (string, error) {
	if repoDir != "" {
		args = append([]string{"-C", repoDir}, args...)
	}
	out, err := exec.Command("git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

func refExists(repoDir, ref string) bool {
	_, err := gitOut(repoDir, "rev-parse", "--verify", "-q", ref+"^{commit}")
	return err == nil
}

// remoteOf is the remote-tracking branch a ref stands for: a local
// branch's upstream (main → origin/main), or origin/<ref> when there's no
// local branch of that name. ok is false for anything else, such as a
// commit, a tag or a local-only branch.
func remoteOf(repoDir, ref string) (remote, branch string, ok bool) {
	if refExists(repoDir, "refs/heads/"+ref) {
		up, err := gitOut(repoDir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", ref+"@{upstream}")
		if err != nil {
			return "", "", false
		}
		remote, branch, ok = strings.Cut(up, "/")
		return remote, branch, ok
	}
	if refExists(repoDir, "refs/remotes/origin/"+ref) {
		return "origin", ref, true
	}
	return "", "", false
}

// StartPoint is where a new branch based on ref starts: the remote's copy
// of it, fetched first, since the local branch is often days behind. If
// the fetch fails it's the copy from the last fetch, which is never older
// than the local branch's last pull.
func StartPoint(repoDir, ref string) string {
	remote, branch, ok := remoteOf(repoDir, ref)
	if !ok {
		return ref
	}
	tracking := remote + "/" + branch
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	args := []string{"fetch", "--quiet", remote, branch}
	if repoDir != "" {
		args = append([]string{"-C", repoDir}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if msg == "" {
			msg = err.Error()
		}
		fmt.Fprintf(os.Stderr, "wisp: couldn't fetch %s (%s); branching from %s as last fetched\n", tracking, msg, tracking)
	}
	if !refExists(repoDir, "refs/remotes/"+tracking) {
		return ref
	}
	return tracking
}

// remoteBranch is origin/<name> when origin has a branch of that name,
// fetched first, else "". When the fetch fails for another reason (no
// network), the copy from the last fetch stands; when origin says the
// branch is gone, a leftover copy doesn't.
func remoteBranch(repoDir, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	args := []string{"fetch", "--quiet", "origin", name}
	if repoDir != "" {
		args = append([]string{"-C", repoDir}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil && strings.Contains(string(out), "couldn't find remote ref") {
		return ""
	}
	if !refExists(repoDir, "refs/remotes/origin/"+name) {
		return ""
	}
	return "origin/" + name
}

// DeleteMergedBranch deletes a branch whose commits are all in base (as
// the remote has it or locally), in the branch's own upstream, or in the
// remote's default branch. Unlike git branch -d, it doesn't judge by
// whatever the main checkout has checked out.
func DeleteMergedBranch(repoDir, branch, base string) error {
	var into []string
	add := func(ref string) {
		if ref != "" && refExists(repoDir, ref) {
			into = append(into, ref)
		}
	}
	if up, err := gitOut(repoDir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", branch+"@{upstream}"); err == nil {
		add(up)
	}
	if base != "" {
		if remote, b, ok := remoteOf(repoDir, base); ok {
			add(remote + "/" + b)
		}
		add(base)
	}
	add("origin/HEAD")
	for _, ref := range into {
		if _, err := gitOut(repoDir, "merge-base", "--is-ancestor", branch, ref); err == nil {
			if out, err := exec.Command("git", "-C", repoDir, "branch", "-D", branch).CombinedOutput(); err != nil {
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
