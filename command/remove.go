package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/config"
	"wisp/log"
	"wisp/pick"
	"wisp/setup"
	"wisp/tmux"
	"wisp/workspace"
	"wisp/worktree"
)

const removeUsage = "usage: wisp remove <name> [--force] [--delete-branch] [--task]"

// RunRemove is `wisp remove <name> [--force] [--delete-branch]`: it stops
// the session, runs the hooks, stops whatever listens in the workspace's
// port block, removes the worktree and its folder, and deletes the record,
// which frees the number. The branch stays unless --delete-branch, and
// only if it's merged into the base branch (as the remote has it), its
// upstream or the remote's default branch.
func RunRemove(args []string) {
	args, force := takeFlag(args, "--force")
	args, deleteBranch := takeFlag(args, "--delete-branch")
	args, task := takeFlag(args, "--task")
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, removeUsage)
		os.Exit(1)
	}

	st := openStore()
	var targets []*workspace.Workspace
	if task {
		ws, err := workspace.ResolveSession(st, args[0], currentRepoName())
		if err != nil {
			fatal("%v", err)
		}
		targets = ws
	} else {
		w := resolve(st, args[0])
		if err := taskGuard(args[0], w, task); err != nil {
			fatal("%v", err)
		}
		targets = []*workspace.Workspace{w}
	}
	remaining, _ := workspace.SessionWorkspaces(st, targets[0].SessionID)
	st.Close()

	// Checked here, for every workspace, before anything changes.
	for _, w := range targets {
		if worktree.IsWorktree(w.WorktreePath) {
			dirty, unpushed := gitUnsaved(w.WorktreePath)
			if err := refuseRemove(w.Qualified(), dirty, unpushed, force); err != nil {
				fatal("%v", err)
			}
		}
	}
	flags := []string{}
	if deleteBranch {
		flags = append(flags, "--delete-branch")
	}

	// If the session goes and we are inside it, switch away and run
	// cleanup in the background so the user doesn't have to wait.
	sessionName := targets[0].SessionName()
	sessionGoes := len(targets) >= len(remaining)
	if sessionGoes && tmux.SessionExists(sessionName) && tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLast(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
		for _, w := range targets {
			fmt.Printf("wisp: removing workspace '%s'\n", w.Qualified())
		}
		var names []string
		for _, w := range targets {
			names = append(names, w.Qualified())
		}
		spawnCleanup(names, flags) // one process, removing them in turn
		return
	}
	for _, w := range targets {
		cleanup(w.Qualified(), deleteBranch)
	}
}

// taskGuard keeps one command from removing a task's repos by accident:
// a workspace in a task is removed by its qualified name, or with --task.
func taskGuard(name string, w *workspace.Workspace, task bool) error {
	if task || !w.InTask || strings.Contains(name, "/") {
		return nil
	}
	return fmt.Errorf("%s is a task; remove one repo's workspace by its full name, such as %s, or all of them with --task", w.SessionName(), w.Qualified())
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
	return fmt.Errorf("%s has %s; push or commit them, archive it (wisp archive), or pass --force", name, strings.Join(what, " and "))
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
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: wisp _cleanup <name>… [--delete-branch]")
		os.Exit(1)
	}
	for _, name := range args {
		cleanup(name, deleteBranch)
	}
}

func spawnCleanup(names []string, flags []string) {
	exe, err := os.Executable()
	if err != nil {
		fatal("failed to resolve executable path: %v", err)
	}
	cmd := exec.Command(exe, append(append([]string{"_cleanup"}, names...), flags...)...)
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
	// A task's session stays while other repos are in it; only this repo's
	// windows close.
	others := 0
	if ws.InTask {
		if members, err := workspace.SessionWorkspaces(st, ws.SessionID); err == nil {
			others = len(members) - 1
		}
	}
	hasSession := tmux.SessionExists(sessionName)
	if hasSession && others > 0 {
		closeRepoWindows(sessionName, ws.RepoName)
		hasSession = false
	}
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

	// Deleting a worktree's files takes about a minute (node_modules), so
	// the folder moves into the trash, which is instant, and _purge
	// deletes it in the background.
	trashed := false
	if worktree.Exists(ws.WorktreePath) && insideDir(ws.WorktreePath, cfg.WorktreeDir) {
		if _, err := worktree.Trash(ws.WorktreePath, trashDir(cfg), ws.RepoName+"-"+ws.Name, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: couldn't move %s to the trash (%v); removing it here\n", ws.WorktreePath, err)
		} else {
			trashed = true
		}
	}
	if !trashed {
		if isWorktree {
			if err := worktree.Remove(ws.WorktreePath); err != nil {
				fatal("failed to remove worktree: %v", err)
			}
		}
		// git leaves ignored files (node_modules, .cert) behind; the folder
		// goes too, so no record points at an empty folder again.
		if worktree.Exists(ws.WorktreePath) {
			if insideDir(ws.WorktreePath, cfg.WorktreeDir) {
				if err := os.RemoveAll(ws.WorktreePath); err != nil {
					fmt.Fprintf(os.Stderr, "wisp: warning: removing %s: %v\n", ws.WorktreePath, err)
				}
			} else {
				fmt.Fprintf(os.Stderr, "wisp: left %s in place: it's outside %s\n", ws.WorktreePath, cfg.WorktreeDir)
			}
		}
	}

	if branch != "" && repoDir != "" {
		if err := worktree.DeleteMergedBranch(repoDir, branch, cfg.DefaultBaseRef); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: kept branch %s: %v\n", branch, err)
		} else {
			fmt.Printf("wisp: deleted branch %s\n", branch)
		}
	}

	if err := setup.RemoveLogs(st, ws.ID); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: removing setup logs: %v\n", err)
	}
	if err := workspace.Delete(st, ws); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}

	if ws.InTask && others == 0 && insideDir(ws.Folder, cfg.WorktreeDir) {
		os.RemoveAll(ws.Folder) // the task folder, with its .claude link
	}
	if hasSession {
		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
	}
	// Once the session is gone, so nothing of it still writes in there.
	if trashed {
		startPurge(cfg)
		fmt.Printf("wisp: deleting its files in the background (log: %s)\n", purgeLog())
	}
	if hasSession {
		cwd, _ := os.Getwd()
		if err := runHooks("after-session-remove", cfg, repoHooks, cwd, hookEnv); err != nil {
			fatal("%v", err)
		}
	}
	cwd, _ := os.Getwd()
	if err := runHooks("after-workspace-remove", cfg, repoHooks, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("wisp: removed workspace '%s'\n", name)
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
				fmt.Printf("wisp: stopped process %d, listening on ports %d–%d\n", pid, base, base+9)
			}
		}
	}
}

// closeRepoWindows closes a repo's repo:window windows in a task's session.
func closeRepoWindows(session, repo string) {
	out, err := tmux.Output("list-windows", "-t", "="+session, "-F", "#{window_id}\t#{window_name}")
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		id, name, _ := strings.Cut(line, "\t")
		if strings.HasPrefix(name, repo+":") {
			tmux.Run("kill-window", "-t", id)
		}
	}
}
