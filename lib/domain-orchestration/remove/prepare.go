package remove

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/stdio"
	rebuild "wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Usage is wisp remove's usage line.
const Usage = "usage: wisp remove <task>[/<repo>] [--force | --allow-unpushed] [--delete-branch]"

// Request is a wisp remove as its caller asked for it: what to remove
// (<task>, or <task>/<repo>), and its flags. AllowUnpushed is the
// picker's: you confirmed the unpushed commits, which stay on the branch;
// uncommitted changes are still refused.
type Request struct {
	Ref                                string
	Force, AllowUnpushed, DeleteBranch bool
}

// Line is a line Prepare says, on stdout or stderr.
type Line struct {
	Text   string
	Stdout bool
}

// Prepared is what Prepare planned: the run to start, and the lines to
// say first. InOwnSession is a remove that closes the window its caller
// runs in, the whole session or the repo's own: its caller leaves the run
// to wispd rather than watch it, or it would die with its window
// partway through.
type Prepared struct {
	Begin        run.Begin
	Lines        []Line
	InOwnSession bool
}

// Prepare is wisp remove's checks and plan, for ctx's caller in the
// folder cwd, with ctx's environment (stdio.Env) its terminal's: what
// req.Ref names, the policy as the caller asks it (worktree/force-remove
// when forced; task/remove when the whole task goes, or its last
// worktree; else worktree/remove), a run that holds the task (parked: the
// parked error; else busy), then for each worktree a main checkout, which
// remove never deletes, and work it would lose, unless forced. Nothing
// changes before the run.
func Prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	var p Prepared
	pane := paneOf(ctx)
	t, err := resolve(st, cfg, req.Ref, cwd, pane.session)
	if err != nil {
		return p, err
	}
	if err := mayPlan(ctx, t, req.Force || req.AllowUnpushed); err != nil {
		return p, err
	}
	if err := meetHolder(st, t.Task.ID); err != nil {
		return p, err
	}
	targets := t.Worktrees()
	for _, w := range targets {
		if err := refuseMainCheckout(w); err != nil {
			return p, err
		}
		if !req.Force {
			if err := worktree.RefuseUnsaved(ctx, w.Path, w.Address(), req.AllowUnpushed); err != nil {
				return p, err
			}
		}
	}
	in, err := input(ctx, st, cfg, t, req, cwd)
	if err != nil {
		return p, err
	}
	p.Begin = run.Begin{Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(),
		Task: in.Task, Input: in}

	// Removing closes windows: the whole session if it goes, else each
	// repo's own. Only the session tagged with the task's id closes
	// (in.Running): one that only has its name keeps running.
	if in.Running && pane.session != "" && pane.session == in.Session && (in.TaskGoes || closesWindow(targets, pane.window)) {
		if in.TaskGoes && !otherSession(in.Session) {
			return Prepared{}, errs.New(errs.Internal, "failed to switch away from session: no other tmux session to switch to")
		}
		p.InOwnSession = true
		for _, w := range targets {
			p.Lines = append(p.Lines, Line{Text: "wisp: removing " + w.Address(), Stdout: true})
		}
	}
	return p, nil
}

// callerPane is where the caller runs in tmux: its pane's session and
// window, from its environment's TMUX_PANE. Empty outside tmux, in a pane
// of another tmux server than wisp's, or when tmux can't say.
type callerPane struct{ session, window string }

// paneOf is the caller's pane, when its TMUX names the server wisp's tmux
// talks to: pane ids repeat across servers (tmux -L, a nested tmux), so
// the pane is asked for its server's socket too, which must be the first
// field of TMUX.
func paneOf(ctx context.Context) callerPane {
	id := stdio.Getenv(ctx, "TMUX_PANE")
	socket, _, _ := strings.Cut(stdio.Getenv(ctx, "TMUX"), ",")
	if id == "" || socket == "" {
		return callerPane{}
	}
	out, err := tmux.DisplayMessage(id, "#{socket_path}\t#{session_name}\t#{window_name}")
	if err != nil {
		return callerPane{}
	}
	parts := strings.SplitN(strings.TrimRight(out, "\n"), "\t", 3)
	if len(parts) != 3 || parts[0] != socket {
		return callerPane{}
	}
	return callerPane{session: parts[1], window: parts[2]}
}

// resolve is what ref names (task.Resolve), in one read-only transaction:
// with none, the task cwd is in, else the one of the caller's session. A
// record of the old layout is refused: only wisp migrate changes it.
func resolve(st *sqlite.Store, cfg Config, ref, cwd, sessionName string) (task.Target, error) {
	if ref != "" {
		sessionName = ""
	}
	tx, err := st.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return task.Target{}, err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	t, err := task.Resolve(tx, cfg.Task.TasksDir, ref, cwd, sessionName)
	if err != nil {
		return t, err
	}
	if t.OldLayout(cfg.Task.TasksDir) {
		return task.Target{}, errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", t.Name())
	}
	return t, nil
}

// mayPlan asks the policy, as ctx's caller, what removing t needs:
// forced is --force or --allow-unpushed. The last worktree takes the task
// with it.
func mayPlan(ctx context.Context, t task.Target, forced bool) error {
	if forced {
		if err := check.Check(ctx, "worktree", "force-remove", check.Facts{}); err != nil {
			return err
		}
	}
	if t.Worktree == nil || len(t.Members) <= 1 {
		return check.Check(ctx, "task", "remove", check.Facts{Task: string(t.Task.ID)})
	}
	return check.Check(ctx, "worktree", "remove", worktreeFacts(t.Worktree))
}

// worktreeFacts are what the policy asks of a worktree to remove: its
// task, and the task whose agent added it. A worktree the user added, or
// whose adder isn't known, has no such task, so no agent added it.
func worktreeFacts(w *task.Worktree) check.Facts {
	f := check.Facts{Task: string(w.TaskID), Worktree: string(w.ID)}
	if w.AddedBy.Kind == actor.Agent {
		f.AddedByTask = w.AddedBy.TaskID
	}
	return f
}

// meetHolder is Decisions 12 and 14 for an unfinished run that holds the
// task: parked, it is the parked error; else busy, which wispd's runner
// meets (an interrupted one it resumes).
func meetHolder(st *sqlite.Store, id task.ID) error {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return err
	}
	h, held := unfinished[id.Qid()]
	switch {
	case !held:
		return nil
	case h.State == run.Parked:
		return &run.ParkedError{Run: h, Held: true}
	}
	return &run.BusyError{Holder: h}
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

// closesWindow reports whether removing targets from a task whose session
// stays closes the window named window.
func closesWindow(targets []*task.Worktree, window string) bool {
	for _, w := range targets {
		if w.InTask && session.IsRepoWindow(window, w.RepoName) {
			return true
		}
	}
	return false
}

// otherSession reports whether a session other than name runs, for a
// terminal to switch to.
func otherSession(name string) bool {
	running, err := session.Running()
	if err != nil {
		return true // the switch says what's wrong
	}
	for s := range running {
		if s != name {
			return true
		}
	}
	return false
}

// input is the remove of t's worktrees as the run takes it, read before
// anything changes:
//   - the task's session, the one tagged with its id, else the one of
//     its name, and whether the tagged one runs;
//   - its port block's number, read before the block is freed;
//   - its folder, "" for a folder outside the tasks folder and the old
//     root, the only places wisp deletes from (a record of the old
//     layout is refused before this);
//   - the trash, in the root that holds the worktrees, and every other
//     worktree's path, which the task's folder keeps if it holds one.
func input(ctx context.Context, st *sqlite.Store, cfg Config, t task.Target, req Request, cwd string) (Input, error) {
	targets := t.Worktrees()
	first := targets[0]
	key := first.TaskID.Qid()
	number, err := rebuild.Number(st, first.TaskID, first.SessionName())
	if err != nil {
		return Input{}, err
	}
	tagged, err := session.FindTagged(key)
	if err != nil {
		return Input{}, err
	}
	tasksDir, oldRoot := cfg.Task.TasksDir, cfg.Worktree.OldRoot
	in := Input{
		TaskID: first.TaskID, Task: first.TaskName, Session: tagged, Running: tagged != "",
		TaskGoes: len(targets) >= len(t.Members), Number: number,
		Force: req.Force, AllowUnpushed: req.AllowUnpushed, DeleteBranch: req.DeleteBranch,
		TrashDir: trash.DirFor(tasksDir, oldRoot, first.Path), PurgeLog: filepath.Join(runs.LogDir(st), "purge.log"),
		BaseRef: cfg.Worktree.DefaultBaseRef,
	}
	if tagged == "" {
		in.Session = first.SessionName()
	}
	if first.InTask && (paths.Inside(first.Folder, tasksDir) || paths.Inside(first.Folder, oldRoot)) {
		in.Folder = first.Folder
	}
	for _, w := range targets {
		tg, err := target(ctx, st, cfg, w, number, req.DeleteBranch, cwd)
		if err != nil {
			return Input{}, err
		}
		in.Targets = append(in.Targets, tg)
	}
	all, err := task.List(st)
	if err != nil {
		return Input{}, err
	}
	for _, w := range all {
		if !slices.ContainsFunc(targets, func(o *task.Worktree) bool { return o.ID == w.ID }) {
			in.Others = append(in.Others, w.Path)
		}
	}
	return in, nil
}

// target is w as the run removes it, read while the worktree is there:
// the repo git forgets it in, and its branch, for --delete-branch. A
// worktree deleted by hand is still registered in its repo, if the repo
// can be found (task.MainCheckoutOf), and the registration names its
// branch. Teardown runs in the worktree while it's there, else in cwd.
func target(ctx context.Context, st *sqlite.Store, cfg Config, w *task.Worktree, number int, deleteBranch bool, cwd string) (Target, error) {
	isWorktree := worktree.IsWorktree(w.Path)
	teardownDir := w.Path
	if !worktree.Exists(w.Path) {
		teardownDir = cwd
	}
	branch, repoDir := "", ""
	if isWorktree {
		repoDir = repo.MainCheckout(ctx, w.Path)
		if repoDir == "" {
			repoDir = task.MainCheckoutOf(ctx, st, w, cwd) // git has lost track of the worktree
		}
		if deleteBranch {
			branch = worktree.Branch(w.Path)
		}
	} else {
		repoDir = task.MainCheckoutOf(ctx, st, w, cwd)
		if deleteBranch && repoDir != "" {
			branch = worktree.MissingBranch(ctx, repoDir, w.Path)
		}
	}
	logs, err := runs.LogFiles(st, w.ID)
	if err != nil {
		return Target{}, err
	}
	row := w.WorktreeRow()
	row.Missing = !isWorktree // the branch step says why it kept a branch it couldn't reach
	env := scripts.Env{Name: w.Name, Repo: w.Repo, WorktreePath: w.Path, SessionName: w.SessionName(), Exec: cfg.Setup.Exec,
		Number: number, TaskQID: string(w.TaskID), TaskDisplayID: w.TaskID.DisplayID()}
	return Target{
		Worktree: row, Address: w.Address(), RepoDir: repoDir, Branch: branch, TeardownDir: teardownDir,
		Teardown: cfg.Repo.TeardownFor(w.Repo), Env: env, Logs: logs,
	}, nil
}

// completed is what follows a remove that completed, wherever it ran:
// when the task stays, its skills are linked again (rebuild.LinkSkills),
// so the removed repos' links go, saying on out what failed.
func completed(_ context.Context, st *sqlite.Store, r run.Run, out, _ io.Writer) {
	var in Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		fmt.Fprintf(out, "wisp: warning: reading the remove's input to link its task's skills: %v\n", err)
		return
	}
	if in.TaskGoes {
		return
	}
	ms, err := task.Members(st, in.TaskID)
	if err != nil {
		fmt.Fprintf(out, "wisp: warning: not linking the task's skills: %v\n", err)
		return
	}
	if len(ms) > 0 && ms[0].InTask {
		rebuild.LinkSkills(out, ms[0].Folder, ms, true)
	}
}
