// gateway/git/git.go
package git

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"wisp/lib/common/stdio"
)

// inDir puts -C dir in front of args. An empty dir leaves them alone, so
// git runs in the current folder.
func inDir(dir string, args ...string) []string {
	if dir == "" {
		return args
	}
	return append([]string{"-C", dir}, args...)
}

// command is git in dir ("" for the current folder) with args, as the
// run in ctx runs it (asRun).
func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return asRun(ctx, exec.Command("git", inDir(dir, args...)...))
}

// output runs git in dir ("" for the current folder), as the run in ctx
// does, and returns its standard output.
func output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return command(ctx, dir, args...).Output()
}

// asRun makes cmd, a git command, run as the run in ctx runs it (package
// stdio): the git found on the run's PATH, with the run's environment.
// Outside wispd that is wisp's own. Every git command runs through it.
func asRun(ctx context.Context, cmd *exec.Cmd) *exec.Cmd {
	if path, err := stdio.LookPath(ctx, "git"); err != nil {
		cmd.Err = err
	} else {
		cmd.Path = path
	}
	cmd.Env = stdio.Env(ctx)
	return cmd
}

// toTerminal runs git in dir ("" for the current folder) as the run in
// ctx does (asRun), its output going to the run's (stdio): wisp's own
// outside wispd. A process a git hook leaves holding that output is given
// up on a second after git exits.
func toTerminal(ctx context.Context, dir string, args ...string) error {
	cmd := command(ctx, dir, args...)
	cmd.Stdout, cmd.Stderr = stdio.Stdout(ctx), stdio.Stderr(ctx)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil
}

// Stderr is the message git wrote to stderr when it failed, trimmed, or ""
// when err isn't a failed git run that captured one.
func Stderr(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return strings.TrimSpace(string(exit.Stderr))
	}
	return ""
}

// RefExists reports whether ref names a commit in the repo at repoDir
// ("" for the current folder).
func RefExists(ctx context.Context, repoDir, ref string) bool {
	_, err := output(ctx, repoDir, "rev-parse", "--verify", "-q", ref+"^{commit}")
	return err == nil
}

// Commit is the full id of the commit ref names in the repo or worktree
// at dir ("" for the current folder).
func Commit(ctx context.Context, dir, ref string) (string, error) {
	out, err := output(ctx, dir, "rev-parse", "--verify", "-q", ref+"^{commit}")
	return strings.TrimSpace(string(out)), err
}

// ShowRefExists reports whether ref, spelled out in full (refs/heads/x),
// is a ref in the repo at repoDir.
func ShowRefExists(ctx context.Context, repoDir, ref string) bool {
	return command(ctx, repoDir, "show-ref", "--verify", "--quiet", ref).Run() == nil
}

// LocalBranchExists reports whether the repo at repoDir ("" for the
// current folder) has a local branch called name.
func LocalBranchExists(ctx context.Context, repoDir, name string) bool {
	return command(ctx, repoDir, "rev-parse", "--verify", "refs/heads/"+name).Run() == nil
}

// Upstream is the remote-tracking branch ref is set to follow, such as
// origin/main.
func Upstream(ctx context.Context, repoDir, ref string) ([]byte, error) {
	return output(ctx, repoDir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", ref+"@{upstream}")
}

// IsAncestor reports whether every commit of ancestor is in descendant.
func IsAncestor(ctx context.Context, repoDir, ancestor, descendant string) bool {
	_, err := output(ctx, repoDir, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// Fetch fetches one branch from a remote, as the run in ctx does (asRun:
// its PATH and environment, so its SSH agent), without asking for
// credentials on the terminal, and stops when ctx ends. It returns git's
// combined output.
func Fetch(ctx context.Context, repoDir, remote, branch string) ([]byte, error) {
	cmd := asRun(ctx, exec.CommandContext(ctx, "git", inDir(repoDir, "fetch", "--quiet", remote, branch)...))
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0") // Env is a copy (stdio.Env)
	return cmd.CombinedOutput()
}

// DeleteBranch force-deletes a local branch. It returns git's combined output.
func DeleteBranch(ctx context.Context, repoDir, branch string) ([]byte, error) {
	return command(ctx, repoDir, "branch", "-D", branch).CombinedOutput()
}

// RenameBranch renames the branch checked out in dir from one name to
// another. It returns git's combined output.
func RenameBranch(ctx context.Context, dir, from, to string) ([]byte, error) {
	return command(ctx, dir, "branch", "-m", from, to).CombinedOutput()
}

// WorktreeAddExisting checks out an existing local branch in a new
// worktree at path.
func WorktreeAddExisting(ctx context.Context, repoDir, path, branch string) error {
	return toTerminal(ctx, repoDir, "worktree", "add", path, branch)
}

// WorktreeAddTracking makes a new branch that follows startPoint, and a
// worktree at path on it.
func WorktreeAddTracking(ctx context.Context, repoDir, path, branch, startPoint string) error {
	return toTerminal(ctx, repoDir, "worktree", "add", "--track", "-b", branch, path, startPoint)
}

// WorktreeAddUntracked makes a new branch that follows nothing, starting at
// startPoint, and a worktree at path on it.
func WorktreeAddUntracked(ctx context.Context, repoDir, path, branch, startPoint string) error {
	return toTerminal(ctx, repoDir, "worktree", "add", "--no-track", "-b", branch, path, startPoint)
}

// WorktreeAddNew makes a new branch at HEAD and a worktree at path on it.
func WorktreeAddNew(ctx context.Context, repoDir, path, branch string) error {
	return toTerminal(ctx, repoDir, "worktree", "add", "-b", branch, path)
}

// WorktreeRemove removes the worktree at path, even with changes in it. It
// runs from the worktree itself, so the caller's folder doesn't matter.
func WorktreeRemove(ctx context.Context, path string) error {
	return toTerminal(ctx, path, "worktree", "remove", "--force", path)
}

// WorktreeRepair fixes the links between the repo at repoDir and the
// worktree at path after the worktree's folder moved. It returns git's
// combined output.
func WorktreeRepair(ctx context.Context, repoDir, path string) ([]byte, error) {
	return command(ctx, repoDir, "worktree", "repair", path).CombinedOutput()
}

// CommonDir is the absolute path of the repo's own .git folder, which a
// worktree shares with its main checkout. An empty dir means the current
// folder.
func CommonDir(ctx context.Context, dir string) ([]byte, error) {
	return output(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// MainCheckout is the folder of the main checkout of the repo that path
// (or the current folder, for "") is in, or git's error when it is in none.
func MainCheckout(ctx context.Context, path string) (string, error) {
	out, err := CommonDir(ctx, path)
	if err != nil {
		return "", err
	}
	return filepath.Dir(strings.TrimSpace(string(out))), nil
}

// RemoteURL is the URL of the worktree's origin remote.
func RemoteURL(ctx context.Context, path string) ([]byte, error) {
	return output(ctx, path, "config", "--get", "remote.origin.url")
}

// StatusPorcelain lists the worktree's uncommitted changes, one per line.
func StatusPorcelain(ctx context.Context, path string) ([]byte, error) {
	return output(ctx, path, "status", "--porcelain")
}

// UnpushedCount is how many commits HEAD has that no remote has.
func UnpushedCount(ctx context.Context, path string) ([]byte, error) {
	return output(ctx, path, "rev-list", "--count", "HEAD", "--not", "--remotes")
}

// OnBranch reports whether the worktree's HEAD is on a branch, not detached.
func OnBranch(ctx context.Context, path string) bool {
	return command(ctx, path, "symbolic-ref", "-q", "HEAD").Run() == nil
}

// LastCommitUnix is the time of the worktree's latest commit, in Unix seconds.
func LastCommitUnix(ctx context.Context, path string) ([]byte, error) {
	return output(ctx, path, "log", "-1", "--format=%ct")
}
