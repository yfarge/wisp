package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"ws/config"
	"ws/log"
	"ws/pick"
	"ws/setup"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

const removeUsage = "usage: ws remove <name> [--force] [--delete-branch]"

// RunRemove is `ws remove <name> [--force] [--delete-branch]`: it stops
// the session, runs the hooks, stops whatever listens in the workspace's
// port block, removes the worktree and its folder, and deletes the record,
// which frees the number. The branch stays unless --delete-branch, and
// only if it's merged.
func RunRemove(args []string) {
	args, force := takeFlag(args, "--force")
	args, deleteBranch := takeFlag(args, "--delete-branch")
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, removeUsage)
		os.Exit(1)
	}

	st := openStore()
	ws := resolve(st, args[0])
	st.Close()
	name := ws.Qualified()

	// Checked here, before switching away, so the refusal shows.
	if worktree.IsWorktree(ws.WorktreePath) {
		dirty, unpushed := gitUnsaved(ws.WorktreePath)
		if err := refuseRemove(name, dirty, unpushed, force); err != nil {
			fatal("%v", err)
		}
	}
	flags := []string{}
	if deleteBranch {
		flags = append(flags, "--delete-branch")
	}

	// If we are inside the session being removed, switch away and run
	// cleanup in the background so the user doesn't have to wait.
	sessionName := ws.SessionName()
	if tmux.SessionExists(sessionName) && tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLast(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
		fmt.Printf("ws: removing workspace '%s'\n", name)
		spawnCleanup(name, flags)
		return
	}
	cleanup(name, deleteBranch)
}

// refuseRemove is remove's guard: work that only the worktree holds isn't
// thrown away without --force.
func refuseRemove(name string, dirty, unpushed int, force bool) error {
	if force || (dirty == 0 && unpushed == 0) {
		return nil
	}
	var what []string
	if dirty > 0 {
		what = append(what, fmt.Sprintf("%d uncommitted %s", dirty, plural(dirty, "change", "changes")))
	}
	if unpushed > 0 {
		what = append(what, fmt.Sprintf("%d %s on no remote", unpushed, plural(unpushed, "commit", "commits")))
	}
	return fmt.Errorf("%s has %s; push or commit them, archive it (ws archive), or pass --force", name, strings.Join(what, " and "))
}

// gitUnsaved counts a worktree's uncommitted changes and its commits that
// no remote has.
func gitUnsaved(path string) (dirty, unpushed int) {
	if out, err := exec.Command("git", "-C", path, "status", "--porcelain").Output(); err == nil {
		dirty = countLines(string(out))
	}
	if out, err := exec.Command("git", "-C", path, "rev-list", "--count", "HEAD", "--not", "--remotes").Output(); err == nil {
		unpushed, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	return dirty, unpushed
}

// RunCleanup is the entry point for the internal _cleanup command.
func RunCleanup(args []string) {
	args, deleteBranch := takeFlag(args, "--delete-branch")
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: ws _cleanup <name> [--delete-branch]")
		os.Exit(1)
	}
	cleanup(args[0], deleteBranch)
}

func spawnCleanup(name string, flags []string) {
	exe, err := os.Executable()
	if err != nil {
		fatal("failed to resolve executable path: %v", err)
	}
	cmd := exec.Command(exe, append([]string{"_cleanup", name}, flags...)...)
	// Start a new session so the process survives the tmux session kill.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fatal("failed to spawn cleanup: %v", err)
	}
}

func cleanup(name string, deleteBranch bool) {
	st := openStore()
	defer st.Close()
	ws := resolve(st, name)

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	sessionName := ws.SessionName()
	log.Debug("cleaning up workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	hookEnv := setupEnv(cfg, ws)
	repoHooks := cfg.RepoHooks(ws.Repo)
	isWorktree := worktree.IsWorktree(ws.WorktreePath)

	// Hooks run in the worktree while it's there, else here.
	hookDir := ws.WorktreePath
	if !worktree.Exists(ws.WorktreePath) {
		hookDir, _ = os.Getwd()
	}

	// What --delete-branch needs, read while the worktree is there.
	branch, repoDir := "", ""
	if deleteBranch && isWorktree {
		branch = pick.Branch(ws.WorktreePath)
		repoDir = mainCheckout(ws.WorktreePath)
	}

	if err := runHooks("before-workspace-remove", cfg, repoHooks, hookDir, hookEnv); err != nil {
		fatal("%v", err)
	}
	hasSession := tmux.SessionExists(sessionName)
	if hasSession {
		if err := runHooks("before-session-remove", cfg, repoHooks, hookDir, hookEnv); err != nil {
			fatal("%v", err)
		}
	}

	// Dev servers started outside the session (or that outlive it) would
	// hold the block's ports.
	if ws.Number > 0 {
		stopListeners(ws.Number)
	}

	if isWorktree {
		if err := worktree.Remove(ws.WorktreePath); err != nil {
			fatal("failed to remove worktree: %v", err)
		}
	}
	// git leaves ignored files (node_modules, .cert) behind; the folder goes
	// too, so no record points at an empty folder again.
	if worktree.Exists(ws.WorktreePath) {
		if insideDir(ws.WorktreePath, cfg.WorktreeDir) {
			if err := os.RemoveAll(ws.WorktreePath); err != nil {
				fmt.Fprintf(os.Stderr, "ws: warning: removing %s: %v\n", ws.WorktreePath, err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "ws: left %s in place: it's outside %s\n", ws.WorktreePath, cfg.WorktreeDir)
		}
	}

	if branch != "" && repoDir != "" {
		if out, err := exec.Command("git", "-C", repoDir, "branch", "-d", branch).CombinedOutput(); err != nil {
			msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			fmt.Fprintf(os.Stderr, "ws: kept branch %s: %s\n", branch, strings.TrimPrefix(msg, "error: "))
		} else {
			fmt.Printf("ws: deleted branch %s\n", branch)
		}
	}

	if err := setup.RemoveLogs(st, ws.ID); err != nil {
		fmt.Fprintf(os.Stderr, "ws: warning: removing setup logs: %v\n", err)
	}
	if err := workspace.Delete(st, ws); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}

	if hasSession {
		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
		cwd, _ := os.Getwd()
		if err := runHooks("after-session-remove", cfg, repoHooks, cwd, hookEnv); err != nil {
			fatal("%v", err)
		}
	}
	cwd, _ := os.Getwd()
	if err := runHooks("after-workspace-remove", cfg, repoHooks, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("ws: removed workspace '%s'\n", name)
}

// insideDir reports whether path is strictly inside root.
func insideDir(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// mainCheckout is the repo a worktree belongs to.
func mainCheckout(wt string) string {
	out, err := exec.Command("git", "-C", wt, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	return filepath.Dir(strings.TrimSpace(string(out)))
}

// stopListeners stops the processes listening in a number's port block.
func stopListeners(number int) {
	base := 20000 + 10*number
	out, err := exec.Command("lsof", "-nP", "-t", fmt.Sprintf("-iTCP:%d-%d", base, base+9), "-sTCP:LISTEN").Output()
	if err != nil {
		return // nothing listens
	}
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 1 && pid != os.Getpid() {
			if syscall.Kill(pid, syscall.SIGTERM) == nil {
				fmt.Printf("ws: stopped process %d, listening on ports %d–%d\n", pid, base, base+9)
			}
		}
	}
}
