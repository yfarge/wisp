package task

import (
	"context"
	"database/sql"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Target is what a command's argument names: a whole task, or one
// worktree in it.
type Target struct {
	Task     *Task
	Members  []*Worktree
	Worktree *Worktree // when the argument named one; nil for the whole task
}

// Name is how the target is addressed: <task>, or <task>/<repo>.
func (t Target) Name() string {
	if t.Worktree != nil {
		return t.Worktree.Address()
	}
	return t.Task.Name
}

// Worktrees are the worktrees the target names: one, or every one in
// the task.
func (t Target) Worktrees() []*Worktree {
	if t.Worktree != nil {
		return []*Worktree{t.Worktree}
	}
	return t.Members
}

// One is the one worktree the target names, as wisp's own commands name
// one (wisp _setup, wisp setup --wait): a task with one worktree names
// it too. A task with more is a usage error, and one with none is
// not_found.
func (t Target) One() (*Worktree, error) {
	switch {
	case t.Worktree != nil:
		return t.Worktree, nil
	case len(t.Members) == 1:
		return t.Members[0], nil
	case len(t.Members) == 0:
		return nil, errs.New(errs.NotFound, "%s has no worktrees", t.Task.Name)
	}
	return nil, MoreThanOne(t.Task.Name, t.Members[0].Address())
}

// MoreThanOne is the usage error of a task named where one worktree must
// be: first is the address of its first worktree.
func MoreThanOne(name, first string) error {
	return errs.New(errs.Usage, "%s has more than one worktree; name one, as %s", name, first)
}

// OldLayout reports whether any worktree the target names is in the old
// layout (InOldLayout): a command that changes things refuses it.
func (t Target) OldLayout(tasksDir string) bool {
	for _, w := range t.Worktrees() {
		if InOldLayout(tasksDir, w.Path) {
			return true
		}
	}
	return false
}

// RefuseOldLayout is the conflict of a target in the old layout
// (OldLayout), which only wisp migrate changes; nil for one that isn't.
func (t Target) RefuseOldLayout(tasksDir string) error {
	if t.OldLayout(tasksDir) {
		return errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", t.Name())
	}
	return nil
}

// ErrNotInTask is Current's answer for a folder outside every task.
var ErrNotInTask = errs.New(errs.NotFound, "you're not in a task; name one")

// Resolve resolves a command's argument: "<task>", "<task>/<repo>", a bare
// "<repo>" when cwd is inside a task holding it, or "" for the task whose
// folder holds cwd, else the task whose tmux session is session. The old
// order, <repo>/<task>, is refused with the new form; a record from the
// old layout is still found by its old name (repo/name) or its bare name,
// for the commands that show it. tasksDir is where tasks' folders are;
// it doesn't change what is found.
func Resolve(q sqlite.Tx, tasksDir, arg, cwd, session string) (Target, error) {
	t, err := resolve(q, arg, cwd)
	if err != nil && arg == "" && session != "" {
		if tk, _ := findTask(q, session); tk != nil {
			t, err = TargetOf(q, tk)
		}
	}
	return t, err
}

// ResolveChange is Resolve in one read-only transaction of st's, for a
// command that changes what arg names: a record of the old layout is
// refused, as only wisp migrate changes one.
func ResolveChange(st *sqlite.Store, tasksDir, arg, cwd, session string) (Target, error) {
	tx, err := st.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Target{}, err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	t, err := Resolve(tx, tasksDir, arg, cwd, session)
	if err != nil {
		return t, err
	}
	if err := t.RefuseOldLayout(tasksDir); err != nil {
		return Target{}, err
	}
	return t, nil
}

// resolve is Resolve without the session.
func resolve(q sqlite.Tx, arg, cwd string) (Target, error) {
	if arg == "" {
		t, err := Current(q, cwd)
		if err != nil {
			return Target{}, err
		}
		return TargetOf(q, t)
	}
	if first, rest, ok := strings.Cut(arg, "/"); ok {
		return resolveSlashed(q, arg, first, rest)
	}

	if t, err := findTask(q, arg); err != nil {
		return Target{}, err
	} else if t != nil {
		return TargetOf(q, t)
	}
	if cur, err := Current(q, cwd); err == nil {
		tg, err := TargetOf(q, cur)
		if err != nil {
			return Target{}, err
		}
		if w := memberIn(tg.Members, arg); w != nil {
			tg.Worktree = w
			return tg, nil
		}
		if isRepo, err := worktree.InRepo(q, arg); err != nil {
			return Target{}, err
		} else if isRepo {
			return Target{}, errs.New(errs.NotFound, "%s has no %s worktree", cur.Name, arg)
		}
	}
	if tg, ok, err := oldLayoutByName(q, arg); err != nil || ok {
		return tg, err
	}
	if isRepo, err := worktree.InRepo(q, arg); err != nil {
		return Target{}, err
	} else if isRepo {
		return Target{}, errs.New(errs.NotFound, "you're not in a task; name one, as <task>/%s", arg)
	}
	return Target{}, errs.New(errs.NotFound, "no task called %s", arg)
}

// resolveSlashed reads <task>/<repo>, and a record from the old layout by
// its old name, repo/name.
func resolveSlashed(q sqlite.Tx, arg, first, rest string) (Target, error) {
	t, err := findTask(q, first)
	if err != nil {
		return Target{}, err
	}
	if t != nil {
		tg, err := TargetOf(q, t)
		if err != nil {
			return Target{}, err
		}
		if tg.Worktree = memberIn(tg.Members, rest); tg.Worktree == nil {
			return Target{}, errs.New(errs.NotFound, "%s has no %s worktree", t.Name, rest)
		}
		return tg, nil
	}
	if isRepo, err := worktree.InRepo(q, first); err != nil {
		return Target{}, err
	} else if isRepo {
		if t, err := findTask(q, rest); err != nil {
			return Target{}, err
		} else if t != nil {
			members, err := MembersIn(q, t.ID)
			if err != nil {
				return Target{}, err
			}
			if memberIn(members, first) != nil {
				return Target{}, errs.New(errs.Usage, "%s is the old order: use %s/%s", arg, rest, first)
			}
		}
	}
	// A record from the old layout is its own task, named repo/name.
	if t, err := findTask(q, arg); err != nil {
		return Target{}, err
	} else if t != nil {
		return TargetOf(q, t)
	}
	return Target{}, errs.New(errs.NotFound, "no task called %s", first)
}

// oldLayoutByName finds the record from the old layout with this bare
// name, when there's one.
func oldLayoutByName(q sqlite.Tx, name string) (Target, bool, error) {
	all, err := listIn(q)
	if err != nil {
		return Target{}, false, err
	}
	var found []*Worktree
	for _, w := range all {
		if !w.InTask && w.Name == name {
			found = append(found, w)
		}
	}
	switch len(found) {
	case 0:
		return Target{}, false, nil
	case 1:
		t, err := getTask(q, found[0].TaskID)
		if err != nil {
			return Target{}, false, err
		}
		tg, err := TargetOf(q, t)
		return tg, err == nil, err
	}
	var names []string
	for _, w := range found {
		names = append(names, w.Qualified())
	}
	return Target{}, false, errs.New(errs.Usage, "%s is in more than one repo; use one of: %s", name, strings.Join(names, ", "))
}

// findTask is the task of this name, or nil when there's none.
func findTask(q sqlite.Tx, name string) (*Task, error) {
	return oneTask(q, byNameParams(name))
}

// TargetOf is t as a target: the whole task, with its worktrees.
func TargetOf(q sqlite.Tx, t *Task) (Target, error) {
	members, err := MembersIn(q, t.ID)
	if err != nil {
		return Target{}, err
	}
	return Target{Task: t, Members: members}, nil
}

func memberIn(members []*Worktree, repo string) *Worktree {
	for _, m := range members {
		if m.RepoName == repo {
			return m
		}
	}
	return nil
}

// Current is the task whose folder holds cwd, with symlinks resolved on
// both sides; the innermost, should one folder hold another's.
// ErrNotInTask when none does.
func Current(q sqlite.Tx, cwd string) (*Task, error) {
	all, err := listIn(q)
	if err != nil {
		return nil, err
	}
	here := paths.Real(cwd)
	var best *Worktree
	bestLen := -1
	for _, w := range all {
		for _, dir := range []string{w.Folder, w.Path} {
			if dir == "" {
				continue
			}
			d := paths.Real(dir)
			if (here == d || paths.Inside(here, d)) && len(d) > bestLen {
				best, bestLen = w, len(d)
			}
		}
	}
	if best == nil {
		return nil, ErrNotInTask
	}
	return getTask(q, best.TaskID)
}
