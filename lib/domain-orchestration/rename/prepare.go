package rename

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-repo/repo"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// Request is a wisp rename as its caller asked for it: the task to
// rename, its new name, and --branch, which renames each branch named as
// the task's worktrees are.
type Request struct {
	Ref    string
	To     string
	Branch bool
}

// Line is a line Prepare says, on stdout or stderr.
type Line struct {
	Text   string
	Stdout bool
}

// Prepared is what Prepare planned: the run to start, and the lines to
// say first.
type Prepared struct {
	Begin run.Begin
	Lines []Line
}

// Check is a rename's check of the request's own words, which needs no
// config, so wispd makes it before it reads config.toml, as wisp rename
// did: the new name.
func Check(req Request) error { return task.ValidateName(req.To) }

// Prepare is wisp rename's checks and plan, for ctx's caller in the
// folder cwd, with ctx's environment (stdio.Env) its terminal's: what
// req.Ref names (a task is renamed whole; a record of the old layout is
// refused), task/rename as the caller asks it, a run that holds the task
// (run.Held: parked, the parked error; else busy), then the name it has,
// its session, which must be stopped, as its agents and servers hold the
// old paths, and every collision at once: a worktree, task, folder, tmux
// session or, with --branch, branch of the new name. A branch named
// otherwise keeps its name, and Prepare says so, refused or not: its
// Lines come with the collisions too, to say before them, as wisp rename
// said them. Nothing changes before the run.
func Prepare(ctx context.Context, st *sqlite.Store, cfg Config, req Request, cwd string) (Prepared, error) {
	if err := Check(req); err != nil {
		return Prepared{}, err
	}
	t, err := task.ResolveChange(st, cfg.Task.TasksDir, req.Ref, cwd, session.CallerOf(ctx).Session)
	if err != nil {
		return Prepared{}, err
	}
	if err := check.Check(ctx, "task", "rename", check.Facts{Task: string(t.Task.ID)}); err != nil {
		return Prepared{}, err
	}
	if t.Worktree != nil {
		return Prepared{}, errs.New(errs.Usage, "a task is renamed whole; wisp rename %s <new> renames it", t.Task.Name)
	}
	if err := run.Held(st.DB, t.Task.ID.Qid()); err != nil {
		return Prepared{}, err
	}
	first, newName := t.Members[0], req.To
	oldName, oldSession := first.Name, first.SessionName()
	if newName == oldName {
		return Prepared{}, errs.New(errs.Conflict, "%s is already called %s", oldSession, newName)
	}
	if tmux.SessionExists(oldSession) {
		return Prepared{}, errs.New(errs.Conflict, "%s is running, and its agents and servers hold the old paths. Stop it first with wisp archive %s; wisp resume %s brings it back after the rename",
			oldSession, oldName, newName)
	}
	newSession := newName
	if !first.InTask {
		newSession = first.RepoName + "/" + newName
	}
	oldFolder, newFolder := renamedFolder(first, newName)

	conflicts := task.RenameConflicts(st, t.Members, newName, newSession)
	if first.InTask {
		if err := task.RefuseRepoName(st, newName, nil); err != nil {
			conflicts = append(conflicts, err.Error())
		}
	}
	if _, err := os.Lstat(newFolder); err == nil {
		conflicts = append(conflicts, newFolder+" already exists")
	}
	if tmux.SessionExists(newSession) {
		conflicts = append(conflicts, "a tmux session called "+newSession+" is running")
	}
	var p Prepared
	in := Input{TaskID: first.TaskID, OldName: oldName, NewName: newName, NewSession: newSession,
		OldFolder: oldFolder, NewFolder: newFolder}
	for _, m := range t.Members {
		mv := Move{Worktree: m.ID, Repo: m.RepoName, From: m.Path, To: paths.Moved(m.Path, oldFolder, newFolder)}
		if worktree.IsWorktree(m.Path) {
			mv.RepoDir = repo.MainCheckout(ctx, m.Path)
		}
		if req.Branch && mv.RepoDir != "" {
			switch b := worktree.Branch(m.Path); {
			case b != oldName:
				p.Lines = append(p.Lines, Line{Text: fmt.Sprintf("wisp: %s's branch is %s, not %s; it keeps it", m.Qualified(), b, oldName)})
			case git.ShowRefExists(ctx, mv.RepoDir, "refs/heads/"+newName):
				conflicts = append(conflicts, fmt.Sprintf("%s already has a branch %s", m.RepoName, newName))
			default:
				mv.RenameBranch = true
			}
		}
		in.Moves = append(in.Moves, mv)
	}
	if len(conflicts) > 0 {
		return Prepared{Lines: p.Lines}, errs.New(errs.Conflict, "can't rename %s to %s:\n  %s", oldSession, newName, strings.Join(conflicts, "\n  "))
	}
	p.Begin = run.Begin{Workflow: Name, Plan: Plan(in), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(),
		Task: oldSession, Input: in}
	return p, nil
}

// renamedFolder is the session's folder now and after the rename: the task
// folder, or a lone worktree's folder, beside where it is.
func renamedFolder(w *task.Worktree, newName string) (string, string) {
	old := w.Folder
	if old == "" {
		old = w.Path
	}
	return old, filepath.Join(filepath.Dir(old), newName)
}
