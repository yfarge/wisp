package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
		if !force {
			if err := worktree.RefuseUnsaved(w.Path, w.Address(), allowUnpushed); err != nil {
				return err
			}
		}
	}
	asked := removeFlags{force: force, allowUnpushed: allowUnpushed, deleteBranch: deleteBranch}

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
		return spawnCleanup(ids, asked.args(), by) // one process, removing them in turn
	}
	for _, w := range targets {
		if err := cleanup(cfg, w.ID, asked, by); err != nil {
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

// gitUnsaved counts a worktree's uncommitted changes and its commits that
// no remote has (worktree.UnsavedIn). err says git couldn't tell, which is
// no reason to think nothing would be lost.
func gitUnsaved(path string) (dirty, unpushed int, err error) {
	u, err := worktree.UnsavedIn(path)
	return u.Dirty, u.Unpushed, err
}

// onBranch reports whether a worktree's HEAD is on a branch, not detached.
func onBranch(path string) bool {
	return git.OnBranch(path)
}

// closesOwnWindow reports whether removing these worktrees from a task
// whose session stays closes the window wisp runs in.
func closesOwnWindow(targets []*task.Worktree) bool {
	own := tmux.CurrentWindowName()
	for _, w := range targets {
		if w.InTask && session.IsRepoWindow(own, w.RepoName) {
			return true
		}
	}
	return false
}

const cleanupUsage = "usage: wisp _cleanup <worktree id>… [--delete-branch]"

// removeFlags are what wisp remove was asked to do, which cleanup does for
// each worktree.
type removeFlags struct {
	force, allowUnpushed, deleteBranch bool
}

// args are the flags _cleanup takes for these.
func (f removeFlags) args() []string {
	args := []string{}
	for _, a := range []struct {
		on   bool
		flag string
	}{{f.force, "--force"}, {f.allowUnpushed, "--allow-unpushed"}, {f.deleteBranch, "--delete-branch"}} {
		if a.on {
			args = append(args, a.flag)
		}
	}
	return args
}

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
//
// remove also passes on --force and --allow-unpushed, which the usage
// doesn't name: the services check each worktree's unsaved work again as
// they trash it, unless forced.
func RunCleanup(args []string) error {
	if err := refuseAgent(caller(), "worktree", "cleanup", policycheck.Facts{}); err != nil {
		return err
	}
	var asked removeFlags
	args, asked.force = takeFlag(args, "--force")
	args, asked.allowUnpushed = takeFlag(args, "--allow-unpushed")
	args, asked.deleteBranch = takeFlag(args, "--delete-branch")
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
		return cleanup(cfg, id, asked, by)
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

// cleanup removes the worktree with this id, as asked, for by, who asked.
// Each step goes through its owner's service, which checks the policy as
// by; cleanup checks the same keys first (checkCleanup), so a remove the
// services would refuse stops before teardown, with nothing half done.
func cleanup(cfg *config.Config, id worktree.ID, asked removeFlags, by actor.Actor) error {
	ctx := actor.With(context.Background(), by)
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
		if asked.deleteBranch {
			branch = worktree.Branch(ws.Path)
		}
	} else {
		repoDir = findRepoOf(st, ws)
		if asked.deleteBranch && repoDir != "" {
			branch = worktree.MissingBranch(repoDir, ws.Path)
		}
	}
	// The task's number, read before its block is freed with its last
	// worktree.
	number, err := taskNumber(st, ws.TaskID, ws.SessionName())
	if err != nil {
		return err
	}
	// A task's session stays while other repos are in it; only this repo's
	// windows close.
	others := 0
	if ws.InTask {
		if members, err := task.Members(st, ws.TaskID); err == nil {
			others = len(members) - 1
		}
	}
	if err := checkCleanup(ctx, ws, others, asked.force); err != nil {
		return err
	}
	row, key := ws.WorktreeRow(), ws.TaskID.Qid()
	if err := setupruns.Teardown(ctx, setupruns.TeardownTarget{
		Worktree: row, TaskID: key, Dir: teardownDir, Commands: cfg.TeardownFor(ws.Repo), Env: setupEnv(cfg, ws, number),
	}); err != nil {
		return err // internal: teardown's error has no code
	}
	// What ran in the worktree stops before it moves.
	if others > 0 {
		if err := closeRepoWindows(ctx, ws, sessionName); err != nil {
			return err
		}
	} else if tmux.SessionExists(sessionName) {
		if err := tmux.KillSession(sessionName); err != nil {
			return errs.New(errs.Internal, "failed to kill tmux session: %w", err)
		}
	}

	// Dev servers started outside the session (or that outlive it) would
	// hold the block's ports. A task's number is shared, so its block is
	// freed only with its last worktree. Only the task's own servers stop:
	// those running in its folder, or in this worktree's path in the old
	// layout.
	if number > 0 && others == 0 {
		if err := ports.StopListeners(ctx, key, number, ws.TaskName, []string{ws.Folder, ws.Path}); err != nil {
			return err
		}
	}

	// Deleting a worktree's files takes about a minute (node_modules), so
	// the folder moves into the trash, which is instant, and _purge
	// deletes it in the background.
	entry, err := trash.Worktree(ctx, key, row, name, trashDirFor(cfg, ws.Path), asked.force, asked.allowUnpushed, time.Now())
	if err != nil {
		return err
	}

	// git forgets a worktree deleted by hand, or one trashed while its .git
	// file pointed elsewhere, so its branch is free and a worktree of the
	// same name can be made again.
	if err := worktree.Forget(ctx, key, row, repoDir); err != nil {
		return err
	}

	switch {
	case !asked.deleteBranch:
	case branch != "" && repoDir != "":
		if err := worktree.DeleteBranch(ctx, key, row, repoDir, branch, cfg.DefaultBaseRef); policyRefused(err) {
			return err
		} else if err != nil {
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
	if err := deleteRecords(ctx, st, ws); policyRefused(err) {
		return err
	} else if err != nil {
		return errs.New(errs.Internal, "failed to delete worktree record: %w", err)
	}
	recordEvent(st, by, eventlog.Event{Kind: eventlog.WorktreeRemoved, Task: ws.TaskName, TaskID: ws.TaskID.Qid(), Repo: ws.RepoName})
	if others == 0 {
		recordEvent(st, by, eventlog.Event{Kind: eventlog.TaskRemoved, Task: ws.TaskName, TaskID: ws.TaskID.Qid()})
	}

	if ws.InTask && others == 0 && insideRoots(cfg, ws.Folder) {
		records, _ := task.List(st)
		var paths []string
		for _, w := range records {
			paths = append(paths, w.Path)
		}
		// Best effort, as the trash is: what's left is .claude and empty
		// folders.
		root := filepath.Dir(trashDirFor(cfg, ws.Folder))
		if err := task.RemoveFolder(ctx, ws.TaskID, ws.Folder, root, paths); policyRefused(err) {
			return err
		}
	}
	// The task stays: the links to this repo's skills go.
	if ws.InTask && others > 0 {
		if members, err := task.Members(st, ws.TaskID); err == nil {
			linkTaskSkills(ws.Folder, members, true)
		} else {
			fmt.Fprintf(os.Stderr, "wisp: warning: not linking the task's skills: %v\n", err)
		}
	}
	if entry != "" {
		startPurge(cfg)
		fmt.Printf("wisp: deleting its files in the background (log: %s)\n", purgeLog())
	}
	fmt.Printf("wisp: removed %s\n", name)
	return nil
}

// checkCleanup checks, as ctx's caller, the keys the services cleanup
// calls check: worktree/remove on ws, worktree/force-remove when forced,
// and task/remove when ws is its task's last worktree (others is 0).
func checkCleanup(ctx context.Context, ws *task.Worktree, others int, force bool) error {
	if err := policycheck.Check(ctx, "worktree", "remove", worktreeFacts(ws)); err != nil {
		return err
	}
	if force {
		if err := policycheck.Check(ctx, "worktree", "force-remove", policycheck.Facts{}); err != nil {
			return err
		}
	}
	if others == 0 {
		return policycheck.Check(ctx, "task", "remove", policycheck.Facts{Task: string(ws.TaskID)})
	}
	return nil
}

// policyRefused reports whether err is the policy's: a refusal, or no caller.
func policyRefused(err error) bool {
	var refusal *policycheck.Refusal
	return errors.As(err, &refusal) || errors.Is(err, policycheck.ErrNoCaller)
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
// as ctx's caller (session.CloseRepoWindows): the session tagged with the
// task's id, under whatever name it has now, or, when none is, one called
// name, which a session made before sessions were tagged is. A window
// that won't close is said and passed over; a refusal stops the remove.
func closeRepoWindows(ctx context.Context, w *task.Worktree, name string) error {
	if tagged := session.Tagged(w.TaskID.Qid()); tagged != "" {
		name = tagged
	}
	err := session.CloseRepoWindows(ctx, w.TaskID.Qid(), w.ID.Qid(), w.AddedBy.TaskID, name, w.RepoName)
	if policyRefused(err) {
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

// deleteRecords removes a worktree's records in one transaction, as ctx's
// caller, each through its owner's service: its setup runs and their status
// (runs), its member row and the worktree (task, through worktree), and
// when it was the task's last, the task (task), its session and so its
// snapshot (session), and its port block (ports). A failure in any part
// leaves them all as they were.
func deleteRecords(ctx context.Context, st *sqlite.Store, w *task.Worktree) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	key := w.TaskID.Qid()
	if err := setupruns.DeleteRunsFor(ctx, tx, setupruns.TeardownTarget{Worktree: w.WorktreeRow(), TaskID: key}); err != nil {
		return err
	}
	left, err := taskmembers.WorktreesOf(tx, w.TaskID)
	if err != nil {
		return err
	}
	taskGone := !slices.ContainsFunc(left, func(id worktree.ID) bool { return id != w.ID })
	if err := task.DeleteRecords(ctx, tx, w.TaskID, []worktree.ID{w.ID}, taskGone); err != nil {
		return err
	}
	if taskGone {
		if err := session.DeleteRecord(ctx, tx, key); err != nil {
			return err
		}
		if err := ports.FreeIn(ctx, tx, key); err != nil {
			return err
		}
	}
	return tx.Commit()
}
