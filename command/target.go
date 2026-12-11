package command

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// target is what a command's argument names: a whole task, or one
// worktree in it.
type target struct {
	Task     *task.Task
	Members  []*task.Worktree
	Worktree *task.Worktree // nil: the whole task
}

// Name is how the target is addressed: <task>, or <task>/<repo>.
func (t target) Name() string {
	if t.Worktree != nil {
		return t.Worktree.Address()
	}
	return t.Task.Name
}

// Worktrees are the worktrees the target names: one, or every one in
// the task.
func (t target) Worktrees() []*task.Worktree {
	if t.Worktree != nil {
		return []*task.Worktree{t.Worktree}
	}
	return t.Members
}

// resolveTarget reads "<task>", "<task>/<repo>", a bare "<repo>" when cwd is
// inside a task holding it, or "" for the task cwd is in. The old order,
// <repo>/<task>, is refused with the new form; a record from the old
// layout is still found by its old name (repo/name) or its bare name, for
// the commands that show it.
func resolveTarget(st *sqlite.Store, cfg *config.Config, arg, cwd string) (target, error) {
	if arg == "" {
		t, err := currentTask(st, cfg, cwd)
		if err != nil {
			return target{}, err
		}
		return taskTarget(st, t)
	}
	if first, rest, ok := strings.Cut(arg, "/"); ok {
		return resolveSlashed(st, arg, first, rest)
	}

	if t, err := findTask(st, arg); err != nil {
		return target{}, err
	} else if t != nil {
		return taskTarget(st, t)
	}
	if cur, err := currentTask(st, cfg, cwd); err == nil {
		tg, err := taskTarget(st, cur)
		if err != nil {
			return target{}, err
		}
		if w := memberIn(tg.Members, arg); w != nil {
			tg.Worktree = w
			return tg, nil
		}
		if isRepo, err := isRepoName(st, arg); err != nil {
			return target{}, err
		} else if isRepo {
			return target{}, errs.New(errs.NotFound, "%s has no %s worktree", cur.Name, arg)
		}
	}
	if tg, ok, err := oldLayoutByName(st, arg); err != nil || ok {
		return tg, err
	}
	if isRepo, err := isRepoName(st, arg); err != nil {
		return target{}, err
	} else if isRepo {
		return target{}, errs.New(errs.NotFound, "you're not in a task; name one, as <task>/%s", arg)
	}
	return target{}, errs.New(errs.NotFound, "no task called %s", arg)
}

// resolveSlashed reads <task>/<repo>, and a record from the old layout by
// its old name, repo/name.
func resolveSlashed(st *sqlite.Store, arg, first, rest string) (target, error) {
	t, err := findTask(st, first)
	if err != nil {
		return target{}, err
	}
	if t != nil {
		tg, err := taskTarget(st, t)
		if err != nil {
			return target{}, err
		}
		if tg.Worktree = memberIn(tg.Members, rest); tg.Worktree == nil {
			return target{}, errs.New(errs.NotFound, "%s has no %s worktree", t.Name, rest)
		}
		return tg, nil
	}
	if isRepo, err := isRepoName(st, first); err != nil {
		return target{}, err
	} else if isRepo {
		if t, err := findTask(st, rest); err != nil {
			return target{}, err
		} else if t != nil {
			members, err := task.Members(st, t.ID)
			if err != nil {
				return target{}, err
			}
			if memberIn(members, first) != nil {
				return target{}, errs.New(errs.Usage, "%s is the old order: use %s/%s", arg, rest, first)
			}
		}
	}
	// A record from the old layout is its own task, named repo/name.
	if t, err := findTask(st, arg); err != nil {
		return target{}, err
	} else if t != nil {
		return taskTarget(st, t)
	}
	return target{}, errs.New(errs.NotFound, "no task called %s", first)
}

// oldLayoutByName finds the record from the old layout with this bare
// name, when there's one.
func oldLayoutByName(st *sqlite.Store, name string) (target, bool, error) {
	all, err := task.List(st)
	if err != nil {
		return target{}, false, err
	}
	var found []*task.Worktree
	for _, w := range all {
		if !w.InTask && w.Name == name {
			found = append(found, w)
		}
	}
	switch len(found) {
	case 0:
		return target{}, false, nil
	case 1:
		t, err := task.GetTask(st, found[0].TaskID)
		if err != nil {
			return target{}, false, err
		}
		tg, err := taskTarget(st, t)
		return tg, err == nil, err
	}
	var names []string
	for _, w := range found {
		names = append(names, w.Qualified())
	}
	return target{}, false, errs.New(errs.Usage, "%s is in more than one repo; use one of: %s", name, strings.Join(names, ", "))
}

// findTask is the task of this name, or nil when there's none.
func findTask(st *sqlite.Store, name string) (*task.Task, error) {
	t, err := task.FindTask(st, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func taskTarget(st *sqlite.Store, t *task.Task) (target, error) {
	members, err := task.Members(st, t.ID)
	if err != nil {
		return target{}, err
	}
	return target{Task: t, Members: members}, nil
}

func memberIn(members []*task.Worktree, repo string) *task.Worktree {
	for _, m := range members {
		if m.RepoName == repo {
			return m
		}
	}
	return nil
}

// isRepoName reports whether a recorded worktree is of a repo by this name.
func isRepoName(st *sqlite.Store, name string) (bool, error) {
	return worktree.InRepo(st.DB, name)
}

// currentTask is the task whose folder holds cwd, with symlinks resolved
// on both sides; the innermost, should one folder hold another's.
// errNotInTask is currentTask's answer for a folder outside every task.
var errNotInTask = errs.New(errs.NotFound, "you're not in a task; name one")

func currentTask(st *sqlite.Store, cfg *config.Config, cwd string) (*task.Task, error) {
	all, err := task.List(st)
	if err != nil {
		return nil, err
	}
	here := realPath(cwd)
	var best *task.Worktree
	bestLen := -1
	for _, w := range all {
		for _, dir := range []string{w.Folder, w.Path} {
			if dir == "" {
				continue
			}
			d := realPath(dir)
			if (here == d || insideDir(here, d)) && len(d) > bestLen {
				best, bestLen = w, len(d)
			}
		}
	}
	if best == nil {
		return nil, errNotInTask
	}
	return task.GetTask(st, best.TaskID)
}

// isOldLayout reports whether a worktree is from the old layout: its
// path isn't under the tasks folder.
func isOldLayout(cfg *config.Config, w *task.Worktree) bool {
	if w.Path == "" {
		return true
	}
	return !insideDir(realPath(w.Path), realPath(cfg.TasksDir))
}

// refuseOldLayout is the gate for the commands that change things: a
// record from the old layout gets only display and migrate.
func refuseOldLayout(cfg *config.Config, t target) error {
	for _, w := range t.Worktrees() {
		if isOldLayout(cfg, w) {
			return errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", t.Name())
		}
	}
	return nil
}

// realPath is p with symlinks resolved, as far as it exists: a missing
// worktree is judged by the folder it was in.
func realPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(realPath(parent), filepath.Base(p))
}

// lookupTarget resolves a command's argument. With none, it's the task
// you're in: by the current folder, else by the tmux session you're in.
func lookupTarget(st *sqlite.Store, cfg *config.Config, arg string) (target, error) {
	cwd, _ := os.Getwd()
	t, err := resolveTarget(st, cfg, arg, cwd)
	if err != nil && arg == "" {
		if s := tmux.CurrentSession(); s != "" {
			if tk, _ := findTask(st, s); tk != nil {
				t, err = taskTarget(st, tk)
			}
		}
	}
	return t, err
}

// lookupChange is lookupTarget for a command that changes things: a record
// from the old layout is refused.
func lookupChange(st *sqlite.Store, cfg *config.Config, arg string) (target, error) {
	t, err := lookupTarget(st, cfg, arg)
	if err != nil {
		return target{}, err
	}
	if err := refuseOldLayout(cfg, t); err != nil {
		return target{}, err
	}
	return t, nil
}

// lookupWorktree resolves an argument that names one worktree, as wisp's
// own commands pass it (setup --wait, setup --run); a task with
// one worktree names it too.
func lookupWorktree(st *sqlite.Store, cfg *config.Config, arg string) (*task.Worktree, error) {
	t, err := lookupTarget(st, cfg, arg)
	if err != nil {
		return nil, err
	}
	switch {
	case t.Worktree != nil:
		return t.Worktree, nil
	case len(t.Members) == 1:
		return t.Members[0], nil
	}
	return nil, errs.New(errs.Usage, "%s has more than one worktree; name one, as %s", t.Task.Name, t.Members[0].Address())
}
