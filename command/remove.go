package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	taskmembers "wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/log"
)

const removeUsage = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"

// RunRemove is `wisp remove <task>[/<repo>] [--force] [--delete-branch]`:
// <task> removes the whole task, <task>/<repo> one repo's worktree (the
// last one takes the task with it). For each worktree it runs teardown,
// stops the session, or the repo's windows, stops the processes running
// in the task's folder that listen in its port block once the task goes,
// removes the worktree and its folder, and deletes the record, which
// frees the number. The branch stays unless --delete-branch, and only if
// it's merged into the base branch (as the remote has it), its upstream
// or the remote's default branch. --task, which removing a whole task
// once needed, is taken and ignored.
func RunRemove(args []string) error {
	args, force := takeFlag(args, "--force")
	// The picker's: you confirmed the unpushed commits, which stay on the
	// branch. Uncommitted changes are still checked for here, at removal.
	args, allowUnpushed := takeFlag(args, "--allow-unpushed")
	args, deleteBranch := takeFlag(args, "--delete-branch")
	args, _ = takeFlag(args, "--task")
	if len(args) != 1 {
		return errs.UsageText(removeUsage)
	}

	cfg, t, by, err := resolveRemove(args[0], force || allowUnpushed)
	if err != nil {
		return err
	}
	targets, remaining := t.Worktrees(), t.Members

	// Checked here, for every worktree, before anything changes.
	for _, w := range targets {
		if err := refuseMainCheckout(w); err != nil {
			return err
		}
		if worktree.IsWorktree(w.Path) {
			dirty, unpushed, checkErr := gitUnsaved(w.Path)
			if allowUnpushed && !force && checkErr == nil && unpushed > 0 {
				// Only a branch keeps them once the worktree goes.
				if !onBranch(w.Path) {
					return errs.New(errs.Conflict, "%s has %d %s on a detached HEAD, which no branch keeps; check out a branch, or pass --force", w.Address(), unpushed, plural(unpushed, "commit", "commits"))
				}
				unpushed = 0
			}
			if err := refuseRemove(w.Address(), dirty, unpushed, checkErr, force); err != nil {
				return err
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
			if err := tmux.SwitchToLast(""); err != nil {
				return errs.New(errs.Internal, "failed to switch away from session: %w", err)
			}
		}
		var ids []string
		for _, w := range targets {
			fmt.Printf("wisp: removing %s\n", w.Address())
			ids = append(ids, string(w.ID))
		}
		return spawnCleanup(ids, flags, by) // one process, removing them in turn
	}
	for _, w := range targets {
		if err := cleanup(cfg, w.ID, deleteBranch, by); err != nil {
			return err
		}
	}
	return nil
}

// resolveRemove reads what wisp remove <arg> removes, and who asks,
// and checks the policy lets them: forced is --force or --allow-unpushed.
// It closes the store before it returns, so the store isn't held open
// while the worktrees are removed.
func resolveRemove(arg string, forced bool) (*config.Config, target, actor.Actor, error) {
	st, err := openStore()
	if err != nil {
		return nil, target{}, actor.Actor{}, err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return nil, target{}, actor.Actor{}, err
	}
	t, err := lookupChange(st, cfg, arg)
	if err != nil {
		return nil, target{}, actor.Actor{}, err
	}
	by := currentActor(st)
	if forced {
		if err := refuseAgent(by, "worktree", "force-remove", policycheck.Facts{}); err != nil {
			return nil, target{}, actor.Actor{}, err
		}
	}
	// The last worktree takes the task with it.
	if t.Worktree == nil || len(t.Members) <= 1 {
		err = refuseAgent(by, "task", "remove", policycheck.Facts{Task: string(t.Task.ID)})
	} else {
		err = refuseAgent(by, "worktree", "remove", worktreeFacts(t.Worktree))
	}
	if err != nil {
		return nil, target{}, actor.Actor{}, err
	}
	return cfg, t, by, nil
}

// worktreeFacts are what the policy asks of a worktree to remove: its
// task, and the task whose agent added it. A worktree the user added, or
// whose adder isn't known, has no such task, so no agent added it.
func worktreeFacts(w *task.Worktree) policycheck.Facts {
	f := policycheck.Facts{Task: string(w.TaskID), Worktree: string(w.ID)}
	if w.AddedBy.Kind == actor.Agent {
		f.AddedByTask = w.AddedBy.TaskID
	}
	return f
}

// refuseMainCheckout keeps remove from deleting a whole repository: a
// record can point at a main checkout (wisp once adopted them), and even
// --force doesn't delete one.
func refuseMainCheckout(w *task.Worktree) error {
	if !worktree.IsMainCheckout(w.Path) {
		return nil
	}
	return errs.New(errs.Conflict, "%s is a repository's main checkout, not a worktree, and wisp doesn't delete repositories; move %s somewhere else, and wisp remove %s then forgets it", w.Address(), w.Path, w.Address())
}

// refuseRemove is remove's guard: work that only the worktree holds isn't
// thrown away without --force, and neither is a worktree git couldn't
// check (checkErr).
func refuseRemove(name string, dirty, unpushed int, checkErr error, force bool) error {
	if force {
		return nil
	}
	if checkErr != nil {
		return errs.New(errs.Conflict, "couldn't check %s for unsaved work (%v); pass --force to remove it anyway", name, checkErr)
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
	return errs.New(errs.Conflict, "%s has %s; push or commit them, archive it (wisp archive), or pass --force", name, strings.Join(what, " and "))
}

// gitUnsaved counts a worktree's uncommitted changes and its commits that
// no remote has. err says git couldn't tell, which is no reason to think
// nothing would be lost.
func gitUnsaved(path string) (dirty, unpushed int, err error) {
	out, err := git.StatusPorcelain(path)
	if err != nil {
		return 0, 0, fmt.Errorf("git status: %v", gitErr(err))
	}
	dirty = countLines(string(out))
	out, err = git.UnpushedCount(path)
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
	return git.OnBranch(path)
}

// gitErr is git's own message when it gave one.
func gitErr(err error) string {
	if msg := lastLine(git.Stderr(err)); msg != "" {
		return msg
	}
	return err.Error()
}

// closesOwnWindow reports whether removing these worktrees from a task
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

const cleanupUsage = "usage: wisp _cleanup <worktree id>… [--delete-branch]"

// RunCleanup is the internal `_cleanup <worktree id>… [--delete-branch]`:
// remove's work, detached from the terminal that asked for it, with its
// output in cleanup.log. Nobody watches that log, so a worktree that fails
// to go also shows in tmux; a failure before then is only in the log.
//
// Only wisp remove starts it, once it has checked each worktree against
// the scope table, so an agent may not run it itself. remove starts it
// without CLAUDECODE, and says who asked in WISP_REMOVED_BY, which the
// events record and the services check as. Anyone can set that, so it is
// never trusted for more: an agent named there may do less than you.
func RunCleanup(args []string) error {
	if err := refuseAgent(caller(), "worktree", "cleanup", policycheck.Facts{}); err != nil {
		return err
	}
	args, deleteBranch := takeFlag(args, "--delete-branch")
	if len(args) == 0 {
		return errs.UsageText(cleanupUsage)
	}
	var ids []worktree.ID
	for _, a := range args {
		id, err := worktree.ParseID(a)
		if err != nil {
			return errs.New(errs.Usage, "not a worktree id: %s", a)
		}
		ids = append(ids, id)
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	by, ok := removedBy()
	if !ok {
		by = currentActor(st) // run by hand: whoever runs it
	} else {
		// Its scope isn't passed along: an agent's is worked out again, as
		// a run's is, for the services that check the scope table.
		if by.Scope, err = runScope(st.DB, by); err != nil {
			logErr("reading the remove's caller's scope", err) // an empty scope: the agent may act on nothing
		}
	}
	// Named as remove names them, for the log and the message in tmux.
	names := map[worktree.ID]string{}
	for _, id := range ids {
		names[id] = string(id)
		if w, err := worktreeByID(st, id); err == nil {
			names[id] = w.Address()
		}
	}
	st.Close()
	return removeEach(ids, names, func(id worktree.ID) error {
		fmt.Printf("%s removing %s\n", time.Now().Format(time.RFC3339), names[id])
		return cleanup(cfg, id, deleteBranch, by)
	}, func(m string) { _ = tmux.ShowMessageUntilKey("", m) })
}

// removeEach removes ids in turn. At the first failure it tells the tmux
// client "wisp: couldn't remove <name>: <err> (log: <cleanupLog>)" and
// returns that error; the rest aren't tried.
func removeEach(ids []worktree.ID, names map[worktree.ID]string, remove func(worktree.ID) error, tell func(string)) error {
	for _, id := range ids {
		if err := remove(id); err != nil {
			tell(fmt.Sprintf("wisp: couldn't remove %s: %s (log: %s)", names[id], err, cleanupLog()))
			return err
		}
	}
	return nil
}

// removedByVar names who asked wisp remove to remove the worktrees, for
// the _cleanup it starts: the actor's JSON, without its scope.
const removedByVar = "WISP_REMOVED_BY"

// removedBy is the actor remove passed to this _cleanup, if any. It takes
// it out of the environment, so teardown and _purge don't inherit it.
func removedBy() (actor.Actor, bool) {
	v, ok := os.LookupEnv(removedByVar)
	if !ok {
		return actor.Actor{}, false
	}
	_ = os.Unsetenv(removedByVar) // only fails for an invalid name
	var a actor.Actor
	if err := json.Unmarshal([]byte(v), &a); err != nil || (a.Kind != actor.User && a.Kind != actor.Agent) {
		fmt.Fprintf(os.Stderr, "wisp: warning: %s=%q names no actor; recording whoever runs this\n", removedByVar, v)
		return actor.Actor{}, false
	}
	return a, true
}

// worktreeByID is the worktree with this id, as task.List reads it.
func worktreeByID(st *sqlite.Store, id worktree.ID) (*task.Worktree, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	for _, w := range all {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, errs.New(errs.NotFound, "no worktree %s", id)
}

func cleanupLog() string { return stateLog("cleanup.log") }

// spawnCleanup starts _cleanup for the worktrees with these ids. The
// child has no CLAUDECODE, so the agent check it makes refuses only an
// agent that runs _cleanup itself; by, who asked, goes along to be
// recorded.
func spawnCleanup(ids, flags []string, by actor.Actor) error {
	b, err := json.Marshal(by) // the scope isn't marshalled
	if err != nil {
		return errs.New(errs.Internal, "failed to spawn cleanup: %w", err)
	}
	env := append(envWithout(os.Environ(), "CLAUDECODE", removedByVar), removedByVar+"="+string(b))
	if err := spawnDetached(append(append([]string{"_cleanup"}, ids...), flags...), env, cleanupLog()); err != nil {
		return errs.New(errs.Internal, "failed to spawn cleanup: %w", err)
	}
	fmt.Printf("wisp: finishing in the background (log: %s)\n", cleanupLog())
	return nil
}

// envWithout is env without the variables named.
func envWithout(env []string, names ...string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(names, name) {
			out = append(out, kv)
		}
	}
	return out
}

// cleanup removes the worktree with this id, for by, who asked.
func cleanup(cfg *config.Config, id worktree.ID, deleteBranch bool, by actor.Actor) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	ws, err := worktreeByID(st, id)
	if err != nil {
		return err
	}
	name := ws.Address()
	if err := refuseOldLayout(cfg, target{Worktree: ws}); err != nil {
		return err
	}
	if err := refuseMainCheckout(ws); err != nil {
		return err
	}
	sessionName := ws.SessionName()
	log.Debug("cleaning up worktree", "name", name, "session", sessionName, "worktree", ws.Path)

	isWorktree := worktree.IsWorktree(ws.Path)

	// Teardown runs in the worktree while it's there, else here.
	teardownDir := ws.Path
	if !worktree.Exists(ws.Path) {
		teardownDir, _ = os.Getwd()
	}

	// Read while the worktree is there: the repo, which git forgets the
	// worktree in, and the branch, for --delete-branch. A worktree deleted
	// by hand is still registered in its repo, if the repo can be found,
	// and the registration names its branch.
	branch, repoDir := "", ""
	if isWorktree {
		repoDir = repo.MainCheckout(ws.Path)
		if repoDir == "" {
			repoDir = findRepoOf(st, ws) // git has lost track of the worktree
		}
		if deleteBranch {
			branch = worktree.Branch(ws.Path)
		}
	} else {
		repoDir = findRepoOf(st, ws)
		if deleteBranch && repoDir != "" {
			branch = worktree.MissingBranch(repoDir, ws.Path)
		}
	}
	// The task's number, read before its block is freed with its last
	// worktree.
	number, err := taskNumber(st, ws.TaskID, ws.SessionName())
	if err != nil {
		return err
	}
	if err := scripts.Run("teardown", cfg.TeardownFor(ws.Repo), nil, teardownDir, setupEnv(cfg, ws, number)); err != nil {
		return err // internal: teardown's error has no code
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
	if tmux.SessionExists(sessionName) {
		if others > 0 {
			if err := closeRepoWindows(actor.With(context.Background(), by), ws, sessionName); err != nil {
				return err
			}
		} else if err := tmux.KillSession(sessionName); err != nil {
			return errs.New(errs.Internal, "failed to kill tmux session: %w", err)
		}
	}

	// Dev servers started outside the session (or that outlive it) would
	// hold the block's ports. A task's number is shared, so its block is
	// freed only with its last worktree. Only the task's own servers stop:
	// those running in its folder, or in this worktree's path in the old
	// layout.
	if number > 0 && others == 0 {
		stopListeners(number, ws.TaskName, []string{ws.Folder, ws.Path})
	}

	// Deleting a worktree's files takes about a minute (node_modules), so
	// the folder moves into the trash, which is instant, and _purge
	// deletes it in the background.
	trashed := false
	if worktree.Exists(ws.Path) && insideRoots(cfg, ws.Path) {
		if _, err := trash.Trash(ws.Path, trashDirFor(cfg, ws.Path), ws.RepoName+"-"+ws.Name, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: warning: couldn't move %s to the trash (%v); removing it here\n", ws.Path, err)
		} else {
			trashed = true
		}
	}
	if !trashed {
		if isWorktree {
			if err := worktree.Remove(ws.Path); err != nil {
				return errs.New(errs.Internal, "failed to remove worktree: %w", err)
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
	// file pointed elsewhere, so its branch is free and a worktree of the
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

	if err := setupruns.RemoveLogs(st, ws.ID); err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: removing setup logs: %v\n", err)
	}
	if err := deleteRecords(st, ws); err != nil {
		return errs.New(errs.Internal, "failed to delete worktree record: %w", err)
	}
	recordEvent(st, by, eventlog.Event{Kind: eventlog.WorktreeRemoved, Task: ws.TaskName, TaskID: ws.TaskID.Qid(), Repo: ws.RepoName})
	if others == 0 {
		recordEvent(st, by, eventlog.Event{Kind: eventlog.TaskRemoved, Task: ws.TaskName, TaskID: ws.TaskID.Qid()})
	}

	if ws.InTask && others == 0 && insideRoots(cfg, ws.Folder) {
		records, _ := task.List(st)
		removeTaskFolder(ws.Folder, records)
	}
	// The task stays: the links to this repo's skills go.
	if ws.InTask && others > 0 {
		if members, err := task.Members(st, ws.TaskID); err == nil {
			linkTaskSkills(ws.Folder, members, true)
		} else {
			fmt.Fprintf(os.Stderr, "wisp: warning: not linking the task's skills: %v\n", err)
		}
	}
	if trashed {
		startPurge(cfg)
		fmt.Printf("wisp: deleting its files in the background (log: %s)\n", purgeLog())
	}
	fmt.Printf("wisp: removed %s\n", name)
	return nil
}

// insideRoots reports whether path is inside the tasks folder or the old
// root: the only places wisp deletes from.
func insideRoots(cfg *config.Config, path string) bool {
	return paths.Inside(path, cfg.TasksDir) || paths.Inside(path, cfg.OldRoot)
}

// findRepoOf finds the main checkout of a worktree whose folder is gone:
// the folder a repo with no origin is keyed by, the repo you're in if it's
// the worktree's, or the repo of another of its worktrees whose folder
// is there. "" when none is.
func findRepoOf(st *sqlite.Store, ws *task.Worktree) string {
	if ws.Repo == "" {
		return "" // a record from before repos with no origin were keyed by folder
	}
	if filepath.IsAbs(ws.Repo) && worktree.IsMainCheckout(ws.Repo) {
		return ws.Repo
	}
	if dir := repo.MainCheckout("."); dir != "" && repo.Of(dir) == ws.Repo {
		return dir
	}
	all, _ := task.List(st)
	for _, w := range all {
		if w.ID != ws.ID && w.Repo == ws.Repo && worktree.IsWorktree(w.Path) {
			if dir := repo.MainCheckout(w.Path); dir != "" {
				return dir
			}
		}
	}
	return ""
}

// closeRepoWindows closes w's repo:window windows in its task's session,
// as ctx's caller (session.CloseRepoWindows). A window that won't close
// is said and passed over; a refusal stops the remove.
func closeRepoWindows(ctx context.Context, w *task.Worktree, sessionName string) error {
	err := session.CloseRepoWindows(ctx, w.TaskID.Qid(), w.ID.Qid(), w.AddedBy.TaskID, sessionName, w.RepoName)
	var refusal *policycheck.Refusal
	if errors.As(err, &refusal) || errors.Is(err, policycheck.ErrNoCaller) {
		return err
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			fmt.Printf("wisp: %v\n", e)
		}
	} else if err != nil {
		fmt.Printf("wisp: %v\n", err)
	}
	return nil
}

// isRepoWindow reports whether a task session's window belongs to a repo:
// its name is repo:window, such as backend:server.
func isRepoWindow(window, repo string) bool {
	return strings.HasPrefix(window, repo+":")
}

// removeTaskFolder deletes a task's folder once its last worktree went.
// Its worktrees are in the trash by then, so what's left is its .claude
// settings and whatever was made at its top. But when it holds a worktree
// that isn't the task's, or another record's path, only .claude and empty
// folders go.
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
		if paths.Inside(w.Path, folder) {
			return true
		}
	}
	found := false
	_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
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

// deleteRecords removes a worktree's records in one transaction: its
// member row (taskmembers), its setup runs and their status (runs), the
// worktree (worktree), and when it was the task's last, the task (task),
// its session and so its snapshot (session), and its port block (ports).
// A failure in any part leaves them all as they were.
func deleteRecords(st *sqlite.Store, w *task.Worktree) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := taskmembers.Remove(tx, w.ID); err != nil {
		return err
	}
	if err := setupruns.DeleteFor(tx, w.ID); err != nil {
		return err
	}
	if err := worktree.Delete(tx, w.ID); err != nil {
		return err
	}
	taskGone, err := task.Delete(tx, w.TaskID)
	if err != nil {
		return err
	}
	if taskGone {
		if err := session.Delete(tx, w.TaskID.Qid()); err != nil {
			return err
		}
		if err := ports.Free(tx, w.TaskID.Qid()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
