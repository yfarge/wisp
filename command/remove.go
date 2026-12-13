package command

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-orchestration/add"
	"wisp/lib/domain-orchestration/remove"
	"wisp/lib/domain-orchestration/resume"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const removeUsage = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"

// RunRemove is `wisp remove <task>[/<repo>] [--force] [--delete-branch]`:
// <task> removes the whole task, <task>/<repo> one repo's worktree (the
// last one takes the task with it). For each worktree it runs teardown,
// stops the session, or the repo's windows, moves the worktree into the
// trash, and deletes its records, which frees the number; once the task
// goes, the processes running in its folder that listen in its port block
// stop, and its folder goes. The branch stays unless --delete-branch, and
// only if it's merged into the base branch (as the remote has it), its
// upstream or the remote's default branch. --task, which removing a whole
// task once needed, is taken and ignored.
//
// Its checks run here, before anything changes. Then it plans the remove
// (remove.Plan), starts its run as you or the agent (startRun), which
// locks the task, and runs it here (runForeground), or hands it off to a
// detached wisp _run (handOff) when the remove closes the window this
// runs in. Until the first worktree is in the trash, a failure or a
// Ctrl-C undoes it; after, it is finished.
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

	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, by, err := settledRemove(st, cfg, args[0], force || allowUnpushed)
	if err != nil || t == nil {
		return err
	}
	targets := t.Worktrees()

	// Checked here, for every worktree, before anything changes.
	for _, w := range targets {
		if err := refuseMainCheckout(w); err != nil {
			return err
		}
		if !force {
			if err := worktree.RefuseUnsaved(context.Background(), w.Path, w.Address(), allowUnpushed); err != nil {
				return err
			}
		}
	}
	in, err := removeInput(st, cfg, t, removeFlags{force: force, allowUnpushed: allowUnpushed, deleteBranch: deleteBranch})
	if err != nil {
		return err
	}
	ctx := context.Background()
	b := run.Begin{Workflow: remove.Name, Plan: remove.Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(),
		Task: in.Task, Input: in}

	// Removing closes windows: the whole session if it goes, else each
	// repo's own. When the window this runs in is one of them, the run
	// goes on detached, or it would die with its window partway through.
	// Only the session tagged with the task's id closes (in.Running): one
	// that only has its name keeps running, so the run stays here.
	if in.Running && tmux.CurrentSession() == in.Session && (in.TaskGoes || closesOwnWindow(targets)) {
		if in.TaskGoes {
			if err := tmux.SwitchToLast(""); err != nil {
				return errs.New(errs.Internal, "failed to switch away from session: %w", err)
			}
		}
		for _, w := range targets {
			fmt.Printf("wisp: removing %s\n", w.Address())
		}
		r, err := startRun(ctx, st, cfg, by, b)
		if err != nil {
			return err
		}
		e, err := newEngine(st, cfg, os.Stderr)
		if err != nil {
			return err
		}
		return handOff(e, r)
	}
	r, err := startRun(ctx, st, cfg, by, b)
	if err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	// Teardown runs in the foreground: in wisp's process group, with the
	// terminal's stdin, so it can prompt, and Ctrl-C reaches it.
	done, err := runForeground(scripts.InForeground(ctx), e, r.ID)
	if err != nil {
		return err
	}
	relinkRemoved(st, done)
	return nil
}

// settledRemove reads what wisp remove <arg> removes, and who asks, once
// no unfinished run holds its task: a run cut short is finished first,
// and a parked or busy one is the error, as Start would meet it
// (Decisions 12, 14 and 29). The remove is planned from the task as it is
// after. A nil target says a remove cut short has taken what arg named:
// there is nothing left to do.
func settledRemove(st *sqlite.Store, cfg *config.Config, arg string, forced bool) (*target, actor.Actor, error) {
	t, by, err := resolveRemove(st, cfg, arg, forced)
	if err != nil {
		return nil, by, err
	}
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return nil, by, err
	}
	h, held := unfinished[t.Task.ID.Qid()]
	if !held {
		return &t, by, nil
	}
	if err := meetHolder(by, h); err != nil {
		return nil, by, err
	}
	t, by, err = resolveRemove(st, cfg, arg, forced)
	if errs.CodeOf(err) == errs.NotFound && h.Workflow == remove.Name {
		return nil, by, nil
	}
	if err != nil {
		return nil, by, err
	}
	return &t, by, nil
}

// resolveRemove reads what wisp remove <arg> removes, and who asks,
// and checks the policy lets them: forced is --force or --allow-unpushed.
func resolveRemove(st *sqlite.Store, cfg *config.Config, arg string, forced bool) (target, actor.Actor, error) {
	t, err := lookupChange(st, cfg, arg)
	if err != nil {
		return target{}, actor.Actor{}, err
	}
	by := currentActor(st)
	if forced {
		if err := refuseAgent(by, "worktree", "force-remove", policycheck.Facts{}); err != nil {
			return target{}, actor.Actor{}, err
		}
	}
	// The last worktree takes the task with it.
	if t.Worktree == nil || len(t.Members) <= 1 {
		err = refuseAgent(by, "task", "remove", policycheck.Facts{Task: string(t.Task.ID)})
	} else {
		err = refuseAgent(by, "worktree", "remove", worktreeFacts(t.Worktree))
	}
	if err != nil {
		return target{}, actor.Actor{}, err
	}
	return t, by, nil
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
	u, err := worktree.UnsavedIn(context.Background(), path)
	return u.Dirty, u.Unpushed, err
}

// onBranch reports whether a worktree's HEAD is on a branch, not detached.
func onBranch(path string) bool {
	return git.OnBranch(context.Background(), path)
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

// removeFlags are what wisp remove was asked to do.
type removeFlags struct {
	force, allowUnpushed, deleteBranch bool
}

// removeInput is the remove of t's worktrees as the run takes it, read
// before anything changes:
//   - the task's session, the one tagged with its id, else the one of
//     its name, and whether the tagged one runs;
//   - its port block's number, read before the block is freed;
//   - its folder, "" for a folder outside the tasks folder and the old
//     root, the only places wisp deletes from (a record of the old
//     layout is refused before this);
//   - the trash, in the root that holds the worktrees, and every other
//     worktree's path, which the task's folder keeps if it holds one.
func removeInput(st *sqlite.Store, cfg *config.Config, t *target, f removeFlags) (remove.Input, error) {
	targets := t.Worktrees()
	first := targets[0]
	key := first.TaskID.Qid()
	number, err := resume.Number(st, first.TaskID, first.SessionName())
	if err != nil {
		return remove.Input{}, err
	}
	tagged, err := session.FindTagged(key)
	if err != nil {
		return remove.Input{}, err
	}
	in := remove.Input{
		TaskID: first.TaskID, Task: first.TaskName, Session: tagged, Running: tagged != "",
		TaskGoes: len(targets) >= len(t.Members), Number: number,
		Force: f.force, AllowUnpushed: f.allowUnpushed, DeleteBranch: f.deleteBranch,
		TrashDir: trashDirFor(cfg, first.Path), PurgeLog: purgeLog(), BaseRef: cfg.DefaultBaseRef,
	}
	if tagged == "" {
		in.Session = first.SessionName()
	}
	if first.InTask && insideRoots(cfg, first.Folder) {
		in.Folder = first.Folder
	}
	for _, w := range targets {
		tg, err := removeTarget(st, cfg, w, number, f.deleteBranch)
		if err != nil {
			return remove.Input{}, err
		}
		in.Targets = append(in.Targets, tg)
	}
	all, err := task.List(st)
	if err != nil {
		return remove.Input{}, err
	}
	for _, w := range all {
		if !slices.ContainsFunc(targets, func(o *task.Worktree) bool { return o.ID == w.ID }) {
			in.Others = append(in.Others, w.Path)
		}
	}
	return in, nil
}

// removeTarget is w as the run removes it, read while the worktree is
// there: the repo git forgets it in, and its branch, for --delete-branch.
// A worktree deleted by hand is still registered in its repo, if the repo
// can be found, and the registration names its branch. Teardown runs in
// the worktree while it's there, else here.
func removeTarget(st *sqlite.Store, cfg *config.Config, w *task.Worktree, number int, deleteBranch bool) (remove.Target, error) {
	isWorktree := worktree.IsWorktree(w.Path)
	teardownDir := w.Path
	if !worktree.Exists(w.Path) {
		teardownDir, _ = os.Getwd()
	}
	branch, repoDir := "", ""
	if isWorktree {
		repoDir = repo.MainCheckout(context.Background(), w.Path)
		if repoDir == "" {
			repoDir = findRepoOf(st, w) // git has lost track of the worktree
		}
		if deleteBranch {
			branch = worktree.Branch(w.Path)
		}
	} else {
		repoDir = findRepoOf(st, w)
		if deleteBranch && repoDir != "" {
			branch = worktree.MissingBranch(context.Background(), repoDir, w.Path)
		}
	}
	logs, err := setupruns.LogFiles(st, w.ID)
	if err != nil {
		return remove.Target{}, err
	}
	row := w.WorktreeRow()
	row.Missing = !isWorktree // the branch step says why it kept a branch it couldn't reach
	return remove.Target{
		Worktree: row, Address: w.Address(), RepoDir: repoDir, Branch: branch, TeardownDir: teardownDir,
		Teardown: cfg.TeardownFor(w.Repo), Env: setupEnv(cfg, w, number), Logs: logs,
	}, nil
}

// relinkRemoved links the task's skills again once a remove that kept the
// task completes, wherever it ran: the removed repos' links go.
func relinkRemoved(st *sqlite.Store, r run.Run) {
	var in remove.Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		logErr("reading the remove's input to link its task's skills", err)
		return
	}
	if in.TaskGoes {
		return
	}
	members, err := task.Members(st, in.TaskID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: warning: not linking the task's skills: %v\n", err)
		return
	}
	if len(members) > 0 && members[0].InTask {
		add.LinkSkills(os.Stderr, members[0].Folder, members, true)
	}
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
	if dir := repo.MainCheckout(context.Background(), "."); dir != "" && repo.Of(context.Background(), dir) == ws.Repo {
		return dir
	}
	all, _ := task.List(st)
	for _, w := range all {
		if w.ID != ws.ID && w.Repo == ws.Repo && worktree.IsWorktree(w.Path) {
			if dir := repo.MainCheckout(context.Background(), w.Path); dir != "" {
				return dir
			}
		}
	}
	return ""
}
