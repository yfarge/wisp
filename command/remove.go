package command

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/config"
	"wisp/event"
	"wisp/log"
	"wisp/pick"
	"wisp/setup"
	"wisp/store"
	"wisp/task"
	"wisp/tmux"
	"wisp/worktree"
)

const removeUsage = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"

// RunRemove is `wisp remove <task>[/<repo>] [--force] [--delete-branch]`:
// <task> removes the whole task, <task>/<repo> one repo's worktree (the
// last one takes the task with it). For each worktree it stops the
// session, or the repo's windows, runs the hooks, stops whatever listens
// in the task's port block once the task goes, removes the worktree and
// its folder, and deletes the record, which frees the number. The branch
// stays unless --delete-branch, and only if it's merged into the base
// branch (as the remote has it), its upstream or the remote's default
// branch. --task, which removing a whole task once needed, is taken and
// ignored.
func RunRemove(args []string) {
	args, force := takeFlag(args, "--force")
	// The picker's: you confirmed the unpushed commits, which stay on the
	// branch. Uncommitted changes are still checked for here, at removal.
	args, allowUnpushed := takeFlag(args, "--allow-unpushed")
	args, deleteBranch := takeFlag(args, "--delete-branch")
	args, _ = takeFlag(args, "--task")
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, removeUsage)
		os.Exit(1)
	}

	st := openStore()
	cfg := loadConfig()
	t := mustChange(st, cfg, args[0])
	if isAgent() {
		if force || allowUnpushed {
			refuseAgent("force a remove")
		}
		// The last worktree takes the task with it.
		if t.Worktree == nil || len(t.Members) <= 1 {
			refuseAgent("remove a whole task, or its last worktree")
		}
		if err := agentMayRemove(st, currentActor(st), t); err != nil {
			fatal("%v", err)
		}
	}
	targets, remaining := t.Worktrees(), t.Members
	st.Close()

	// Checked here, for every worktree, before anything changes.
	for _, w := range targets {
		if err := refuseMainCheckout(w); err != nil {
			fatal("%v", err)
		}
		if worktree.IsWorktree(w.Path) {
			dirty, unpushed, checkErr := gitUnsaved(w.Path)
			if allowUnpushed && !force && checkErr == nil && unpushed > 0 {
				// Only a branch keeps them once the worktree goes.
				if !onBranch(w.Path) {
					fatal("%s has %d %s on a detached HEAD, which no branch keeps; check out a branch, or pass --force", w.Address(), unpushed, plural(unpushed, "commit", "commits"))
				}
				unpushed = 0
			}
			if err := refuseRemove(w.Address(), dirty, unpushed, checkErr, force); err != nil {
				fatal("%v", err)
			}
		}
	}
	flags := []string{}
	if deleteBranch {
		flags = append(flags, "--delete-branch")
	}

	// Removing closes windows: the whole session if it goes, else each
	// repo's own. When the window this runs in is one of them, the rest
	// runs detached, or it would die with its window partway through.
	sessionName := targets[0].SessionName()
	sessionGoes := len(targets) >= len(remaining)
	if tmux.CurrentSession() == sessionName && (sessionGoes || closesOwnWindow(targets)) {
		if sessionGoes {
			if err := tmux.SwitchToLast(); err != nil {
				fatal("failed to switch away from session: %v", err)
			}
		}
		var names []string
		for _, w := range targets {
			fmt.Printf("wisp: removing %s\n", w.Address())
			names = append(names, w.Address())
		}
		spawnCleanup(names, flags) // one process, removing them in turn
		return
	}
	for _, w := range targets {
		cleanup(w.Address(), deleteBranch)
	}
}

// agentMayRemove lets an agent remove a worktree only from its own task,
// and only one that task's agent added: the newest worktree_added event
// for the repo in the task must be by an agent of that task.
func agentMayRemove(st *store.Store, actor event.Actor, t target) error {
	w := t.Worktree
	if actor.Task != t.Task.Name {
		return fmt.Errorf("agents can't remove another task's worktree; ask the user")
	}
	added, err := event.Find(st, event.WorktreeAdded, "", w.RepoName)
	if err != nil {
		return err
	}
	for _, e := range added {
		if e.TaskID != t.Task.ID {
			continue
		}
		// Its task's name then, whatever it's called now.
		if e.Actor.Kind == event.Agent && e.Actor.Task == e.Task {
			return nil
		}
		break
	}
	return fmt.Errorf("agents can't remove %s: its agent didn't add it; ask the user", w.Address())
}

// refuseMainCheckout keeps remove from deleting a whole repository: a
// record can point at a main checkout (wisp once adopted them), and even
// --force doesn't delete one.
func refuseMainCheckout(w *task.Worktree) error {
	if !worktree.IsMainCheckout(w.Path) {
		return nil
	}
	return fmt.Errorf("%s is a repository's main checkout, not a worktree, and wisp doesn't delete repositories; move %s somewhere else, and wisp remove %s then forgets it", w.Address(), w.Path, w.Address())
}

// refuseRemove is remove's guard: work that only the worktree holds isn't
// thrown away without --force, and neither is a worktree git couldn't
// check (checkErr).
func refuseRemove(name string, dirty, unpushed int, checkErr error, force bool) error {
	if force {
		return nil
	}
	if checkErr != nil {
		return fmt.Errorf("couldn't check %s for unsaved work (%v); pass --force to remove it anyway", name, checkErr)
	}
	if dirty == 0 && unpushed == 0 {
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
// no remote has. err says git couldn't tell, which is no reason to think
// nothing would be lost.
func gitUnsaved(path string) (dirty, unpushed int, err error) {
	out, err := exec.Command("git", "-C", path, "status", "--porcelain").Output()
	if err != nil {
		return 0, 0, fmt.Errorf("git status: %v", gitErr(err))
	}
	dirty = countLines(string(out))
	out, err = exec.Command("git", "-C", path, "rev-list", "--count", "HEAD", "--not", "--remotes").Output()
	if err != nil {
		return 0, 0, fmt.Errorf("git rev-list: %v", gitErr(err))
	}
	if unpushed, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
		return 0, 0, fmt.Errorf("git rev-list: %v", err)
	}
	return dirty, unpushed, nil
}

// onBranch reports whether a worktree's HEAD is on a branch, not detached.
func onBranch(path string) bool {
	return exec.Command("git", "-C", path, "symbolic-ref", "-q", "HEAD").Run() == nil
}

// gitErr is git's own message when it gave one.
func gitErr(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if msg := lastLine(strings.TrimSpace(string(exit.Stderr))); msg != "" {
			return msg
		}
	}
	return err.Error()
}

// closesOwnWindow reports whether removing these workspaces from a task
// whose session stays closes the window wisp runs in.
func closesOwnWindow(targets []*task.Worktree) bool {
	own := tmux.CurrentWindowName()
	for _, w := range targets {
		if w.InTask && isRepoWindow(own, w.RepoName) {
			return true
		}
	}
	return false
}

// RunCleanup is the internal _cleanup command: remove's work, detached
// from the terminal that asked for it, with its output in cleanup.log.
// Nobody watches that log, so a failure also shows in tmux.
func RunCleanup(args []string) {
	args, deleteBranch := takeFlag(args, "--delete-branch")
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: wisp _cleanup <name>… [--delete-branch]")
		os.Exit(1)
	}
	for _, name := range args {
		fmt.Printf("%s removing %s\n", time.Now().Format(time.RFC3339), name)
		onFatal = func(msg string) {
			tmux.Run("display-message", "-d", "0", fmt.Sprintf("wisp: couldn't remove %s: %s (log: %s)", name, msg, cleanupLog()))
		}
		cleanup(name, deleteBranch)
	}
}

func cleanupLog() string { return stateLog("cleanup.log") }

func spawnCleanup(names []string, flags []string) {
	exe, err := os.Executable()
	if err != nil {
		fatal("failed to resolve executable path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(cleanupLog()), 0o700); err != nil {
		fatal("%v", err)
	}
	logFile, err := os.OpenFile(cleanupLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fatal("%v", err)
	}
	defer logFile.Close()
	cmd := exec.Command(exe, append(append([]string{"_cleanup"}, names...), flags...)...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	// Start a new session so the process survives the tmux session kill.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fatal("failed to spawn cleanup: %v", err)
	}
	cmd.Process.Release()
	fmt.Printf("wisp: finishing in the background (log: %s)\n", cleanupLog())
}

func cleanup(name string, deleteBranch bool) {
	st := openStore()
	defer st.Close()
	cfg := loadConfig()
	ws := mustWorktree(st, cfg, name)
	// Before the session goes, and with it the pane this may run in.
	actor := currentActor(st)
	if err := refuseOldLayout(cfg, target{Worktree: ws}); err != nil {
		fatal("%v", err)
	}
	if err := refuseMainCheckout(ws); err != nil {
		fatal("%v", err)
	}
	sessionName := ws.SessionName()
	log.Debug("cleaning up workspace", "name", name, "session", sessionName, "worktree", ws.Path)

	hookEnv := setupEnv(cfg, ws)
	repoHooks := cfg.RepoHooks(ws.Repo)
	isWorktree := worktree.IsWorktree(ws.Path)

	// Hooks run in the worktree while it's there, else here.
	hookDir := ws.Path
	if !worktree.Exists(ws.Path) {
		hookDir, _ = os.Getwd()
	}

	// Read while the worktree is there: the repo, where the after-* hooks
	// run (remove is often run from inside the worktree, which goes to the
	// trash), and the branch, for --delete-branch. A worktree deleted by
	// hand is still registered in its repo, if the repo can be found, and
	// the registration names its branch.
	branch, repoDir := "", ""
	if isWorktree {
		repoDir = mainCheckout(ws.Path)
		if repoDir == "" {
			repoDir = findRepoOf(st, ws) // git has lost track of the worktree
		}
		if deleteBranch {
			branch = pick.Branch(ws.Path)
		}
	} else {
		repoDir = findRepoOf(st, ws)
		if deleteBranch && repoDir != "" {
			branch = worktree.MissingBranch(repoDir, ws.Path)
		}
	}
	afterDir := repoDir
	if afterDir == "" {
		afterDir, _ = os.UserHomeDir()
	}

	if err := runHooks("before-workspace-remove", cfg, repoHooks, hookDir, hookEnv); err != nil {
		fatal("%v", err)
	}
	// A task's session stays while other repos are in it; only this repo's
	// windows close. Either way, what ran in the worktree stops before it
	// moves.
	others := 0
	if ws.InTask {
		if members, err := task.Members(st, ws.TaskID); err == nil {
			others = len(members) - 1
		}
	}
	sessionEnded := false
	if tmux.SessionExists(sessionName) {
		if others > 0 {
			closeRepoWindows(sessionName, ws.RepoName)
		} else {
			if err := runHooks("before-session-remove", cfg, repoHooks, hookDir, hookEnv); err != nil {
				fatal("%v", err)
			}
			if err := tmux.KillSession(sessionName); err != nil {
				fatal("failed to kill tmux session: %v", err)
			}
			sessionEnded = true
		}
	}

	// Dev servers started outside the session (or that outlive it) would
	// hold the block's ports. A task's number is shared, so its block is
	// freed only with its last workspace.
	if ws.Number > 0 && others == 0 {
		stopListeners(ws.Number)
	}

	// Deleting a worktree's files takes about a minute (node_modules), so
	// the folder moves into the trash, which is instant, and _purge
	// deletes it in the background.
	trashed := false
	if worktree.Exists(ws.Path) && insideRoots(cfg, ws.Path) {
		if _, err := worktree.Trash(ws.Path, trashDirFor(cfg, ws.Path), ws.RepoName+"-"+ws.Name, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: couldn't move %s to the trash (%v); removing it here\n", ws.Path, err)
		} else {
			trashed = true
		}
	}
	if !trashed {
		if isWorktree {
			if err := worktree.Remove(ws.Path); err != nil {
				fatal("failed to remove worktree: %v", err)
			}
		}
		// git leaves ignored files (node_modules, .cert) behind; the folder
		// goes too, so no record points at an empty folder again.
		if worktree.Exists(ws.Path) {
			if insideRoots(cfg, ws.Path) {
				if err := os.RemoveAll(ws.Path); err != nil {
					fmt.Fprintf(os.Stderr, "wisp: warning: removing %s: %v\n", ws.Path, err)
				}
			} else {
				fmt.Fprintf(os.Stderr, "wisp: left %s in place: it's outside %s\n", ws.Path, cfg.TasksDir)
			}
		}
	}

	// git forgets a worktree deleted by hand, or one trashed while its .git
	// file pointed elsewhere, so its branch is free and a workspace of the
	// same name can be made again.
	if repoDir != "" {
		worktree.ForgetMissing(repoDir, ws.Path)
	}

	switch {
	case !deleteBranch:
	case branch != "" && repoDir != "":
		if err := worktree.DeleteMergedBranch(repoDir, branch, cfg.DefaultBaseRef); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: kept branch %s: %v\n", branch, err)
		} else {
			fmt.Printf("wisp: deleted branch %s\n", branch)
		}
	case !isWorktree && repoDir == "":
		fmt.Fprintf(os.Stderr, "wisp: kept branch: the worktree is gone, and wisp couldn't find the %s repo to delete it from; in that repo, git worktree prune frees it for git branch -d\n", ws.RepoName)
	case !isWorktree:
		fmt.Fprintf(os.Stderr, "wisp: kept branch: the worktree is gone, and git no longer records which branch it had\n")
	}

	if err := setup.RemoveLogs(st, ws.ID); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: removing setup logs: %v\n", err)
	}
	if err := task.Delete(st, ws); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}
	recordEvent(st, actor, event.Event{Kind: event.WorktreeRemoved, Task: ws.TaskName, TaskID: ws.TaskID, Repo: ws.RepoName})
	if others == 0 {
		recordEvent(st, actor, event.Event{Kind: event.TaskRemoved, Task: ws.TaskName, TaskID: ws.TaskID})
	}

	if ws.InTask && others == 0 && insideRoots(cfg, ws.Folder) {
		records, _ := task.List(st)
		removeTaskFolder(ws.Folder, records)
	}
	if sessionEnded {
		if err := runHooks("after-session-remove", cfg, repoHooks, afterDir, hookEnv); err != nil {
			fatal("%v", err)
		}
	}
	if err := runHooks("after-workspace-remove", cfg, repoHooks, afterDir, hookEnv); err != nil {
		fatal("%v", err)
	}
	if trashed {
		startPurge(cfg)
		fmt.Printf("wisp: deleting its files in the background (log: %s)\n", purgeLog())
	}
	fmt.Printf("wisp: removed %s\n", name)
}

// insideDir reports whether path is strictly inside root.
// insideRoots reports whether path is inside the tasks folder or the old
// root: the only places wisp deletes from.
func insideRoots(cfg *config.Config, path string) bool {
	return insideDir(path, cfg.TasksDir) || insideDir(path, cfg.OldRoot)
}

func insideDir(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// findRepoOf finds the main checkout of a workspace whose worktree is gone:
// the folder a repo with no origin is keyed by, the repo you're in if it's
// the workspace's, or the repo of another of its workspaces whose worktree
// is there. "" when none is.
func findRepoOf(st *store.Store, ws *task.Worktree) string {
	if ws.Repo == "" {
		return "" // a record from before repos with no origin were keyed by folder
	}
	if filepath.IsAbs(ws.Repo) && worktree.IsMainCheckout(ws.Repo) {
		return ws.Repo
	}
	if dir := mainCheckout("."); dir != "" && repoOf(dir) == ws.Repo {
		return dir
	}
	all, _ := task.List(st)
	for _, w := range all {
		if w.ID != ws.ID && w.Repo == ws.Repo && worktree.IsWorktree(w.Path) {
			if dir := mainCheckout(w.Path); dir != "" {
				return dir
			}
		}
	}
	return ""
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
	out, err := tmux.Output("list-windows", "-t", tmux.SessionTarget(session), "-F", "#{window_id}\t#{window_name}")
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		id, name, _ := strings.Cut(line, "\t")
		if isRepoWindow(name, repo) {
			tmux.Run("kill-window", "-t", id)
		}
	}
}

// isRepoWindow reports whether a task session's window belongs to a repo:
// its name is repo:window, such as backend:server.
func isRepoWindow(window, repo string) bool {
	return strings.HasPrefix(window, repo+":")
}

// removeTaskFolder deletes a task's folder once its last workspace went.
// Its worktrees are in the trash by then, so what's left is its .claude
// link and whatever was made at its top. But when it holds a worktree that
// isn't the task's, or another record's path, only the .claude link and
// empty folders go.
func removeTaskFolder(folder string, records []*task.Worktree) {
	if !holdsOtherWork(folder, records) {
		os.RemoveAll(folder)
		return
	}
	os.RemoveAll(filepath.Join(folder, ".claude"))
	removeEmptyDirs(folder)
	fmt.Fprintf(os.Stderr, "wisp: left %s: it holds a worktree that isn't the task's\n", folder)
}

// holdsOtherWork reports whether a record's worktree lies in folder, or a
// git checkout does, two levels down at most.
func holdsOtherWork(folder string, records []*task.Worktree) bool {
	for _, w := range records {
		if insideDir(w.Path, folder) {
			return true
		}
	}
	found := false
	filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.Name() == ".git":
			found = true
			return filepath.SkipAll
		case d.IsDir() && strings.Count(strings.TrimPrefix(p, folder), string(filepath.Separator)) >= 2:
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// removeEmptyDirs removes the empty folders under dir, and dir if it ends
// up empty.
func removeEmptyDirs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmptyDirs(filepath.Join(dir, e.Name()))
		}
	}
	os.Remove(dir) // fails, as it should, unless it's empty
}
