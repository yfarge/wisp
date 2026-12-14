package task_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
)

// targetFixture is a database with tasks in a tasks folder whose worktree
// folders exist (each with a lib folder), and a record from the old layout
// under the old root.
type targetFixture struct {
	st       *sqlite.Store
	tasksDir string
	oldRoot  string
	root     string
}

func newTargetFixture(t *testing.T, tasks map[string][]string) *targetFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(filepath.Join(root, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &targetFixture{st: st, root: root, tasksDir: filepath.Join(root, "tasks"), oldRoot: filepath.Join(root, "old")}
	for name, repos := range tasks {
		folder := filepath.Join(f.tasksDir, name)
		for _, r := range repos {
			w := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r), CreatedAt: time.Now().UTC()}
			tasktest.MustAdd(t, st, w, folder)
			if err := os.MkdirAll(filepath.Join(w.Path, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := &task.Worktree{Name: "old", Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(f.oldRoot, "backend", "old"), CreatedAt: time.Now().UTC()}
	tasktest.MustAddOldLayout(t, st, old)
	if err := os.MkdirAll(old.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *targetFixture) resolve(t *testing.T, arg, cwd string) task.Target {
	t.Helper()
	tg, err := task.Resolve(f.st.DB, f.tasksDir, arg, cwd, "")
	if err != nil {
		t.Fatalf("Resolve(%q) from %s: %v", arg, cwd, err)
	}
	return tg
}

func (f *targetFixture) refused(t *testing.T, arg, cwd, want string) {
	t.Helper()
	if _, err := task.Resolve(f.st.DB, f.tasksDir, arg, cwd, ""); err == nil || err.Error() != want {
		t.Errorf("Resolve(%q) from %s: %v, want %q", arg, cwd, err, want)
	}
}

// codeErr checks err's code and text.
func codeErr(t *testing.T, err error, code errs.Code, text string) {
	t.Helper()
	if err == nil || errs.CodeOf(err) != code || err.Error() != text {
		t.Errorf("got %v (code %q), want %q (code %q)", err, errs.CodeOf(err), text, code)
	}
}

func TestATasksNameIsTheWholeTask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "feat", f.root)
	if tg.Task == nil || tg.Task.Name != "feat" || len(tg.Members) != 2 || tg.Worktree != nil {
		t.Errorf("feat: %+v", tg)
	}
	if tg.Name() != "feat" || len(tg.Worktrees()) != 2 {
		t.Errorf("feat: Name %q, %d worktrees; want feat, 2", tg.Name(), len(tg.Worktrees()))
	}
}

func TestTaskSlashRepoIsOneWorktree(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "feat/frontend", f.root)
	if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree == nil || tg.Worktree.RepoName != "frontend" || len(tg.Members) != 2 {
		t.Errorf("feat/frontend: %+v", tg)
	}
	if ws := tg.Worktrees(); tg.Name() != "feat/frontend" || len(ws) != 1 || ws[0] != tg.Worktree {
		t.Errorf("feat/frontend: Name %q, worktrees %v; want feat/frontend and the one", tg.Name(), ws)
	}
}

func TestABareRepoWorksInsideATask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "backend", filepath.Join(f.tasksDir, "feat", "backend", "lib"))
	if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree == nil || tg.Worktree.RepoName != "backend" {
		t.Errorf("backend from inside feat: %+v", tg)
	}
	// From another repo's worktree in the same task too.
	tg = f.resolve(t, "backend", filepath.Join(f.tasksDir, "feat", "frontend"))
	if tg.Worktree == nil || tg.Worktree.RepoName != "backend" {
		t.Errorf("backend from feat/frontend: %+v", tg)
	}
}

func TestNoNameIsTheTaskYoureIn(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}, "other": {"backend"}})
	for _, cwd := range []string{
		filepath.Join(f.tasksDir, "feat"),
		filepath.Join(f.tasksDir, "feat", "backend", "lib"),
	} {
		tg := f.resolve(t, "", cwd)
		if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree != nil || len(tg.Members) != 2 {
			t.Errorf("from %s: %+v", cwd, tg)
		}
	}
	if _, err := task.Resolve(f.st.DB, f.tasksDir, "", f.root, ""); err == nil {
		t.Error("outside every task: no error")
	}
}

// Outside every task's folder, no name is the task whose session you're
// in. The folder wins over the session.
func TestNoNameOutsideATaskIsTheSessionsTask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}, "other": {"backend"}})
	tg, err := task.Resolve(f.st.DB, f.tasksDir, "", f.root, "feat")
	if err != nil || tg.Task == nil || tg.Task.Name != "feat" || len(tg.Members) != 1 {
		t.Errorf("from feat's session: %+v, %v", tg, err)
	}
	tg, err = task.Resolve(f.st.DB, f.tasksDir, "", filepath.Join(f.tasksDir, "other"), "feat")
	if err != nil || tg.Task == nil || tg.Task.Name != "other" {
		t.Errorf("in other's folder, from feat's session: %+v, %v", tg, err)
	}
	// A session that names no task leaves the folder's answer.
	_, err = task.Resolve(f.st.DB, f.tasksDir, "", f.root, "nosuch")
	codeErr(t, err, errs.NotFound, "you're not in a task; name one")
	if !errors.Is(err, task.ErrNotInTask) {
		t.Errorf("from a session that names no task: %v, want ErrNotInTask", err)
	}
	// The session is only for no name.
	codeErr(t, func() error { _, err := task.Resolve(f.st.DB, f.tasksDir, "nosuch", f.root, "feat"); return err }(), errs.NotFound, "no task called nosuch")
}

// The current folder is found with symlinks resolved on both sides.
func TestTheTaskYoureInIsFoundThroughASymlink(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(f.tasksDir, link); err != nil {
		t.Fatal(err)
	}
	cur, err := task.Current(f.st.DB, filepath.Join(link, "feat", "backend", "lib"))
	if err != nil || cur.Name != "feat" {
		t.Errorf("through a link: %v, %v", cur, err)
	}
	// And the other way round: the tasks folder named through the link.
	f.tasksDir = link
	tg := f.resolve(t, "backend", filepath.Join(f.root, "tasks", "feat", "backend"))
	if tg.Worktree == nil {
		t.Fatalf("tasks folder through a link: %+v", tg)
	}
	if tg.OldLayout(f.tasksDir) {
		t.Error("with the tasks folder named through a link, a task's worktree is in the old layout")
	}
}

func TestTheOldOrderGetsAHint(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	f.refused(t, "backend/feat", f.root, "backend/feat is the old order: use feat/backend")
}

func TestAnUnknownTaskIsNamed(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	f.refused(t, "x", f.root, "no task called x")
	f.refused(t, "x/backend", f.root, "no task called x")
}

func TestARepoNotInTheTaskIsNamed(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"frontend"}, "api": {"backend"}})
	f.refused(t, "feat/backend", f.root, "feat has no backend worktree")
	f.refused(t, "backend", filepath.Join(f.tasksDir, "feat"), "feat has no backend worktree")
}

// A record from the old layout is found by its old name, and by its bare
// name, for the commands that still show it; it's in the old layout, and a
// task's worktree isn't.
func TestAnOldLayoutRecordResolvesAndIsOld(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	for _, arg := range []string{"backend/old", "old"} {
		tg := f.resolve(t, arg, f.root)
		if tg.Task == nil || tg.Task.Name != "backend/old" || len(tg.Members) != 1 {
			t.Errorf("%s: %+v", arg, tg)
			continue
		}
		if !tg.OldLayout(f.tasksDir) {
			t.Errorf("%s isn't in the old layout", arg)
		}
	}
	if tg := f.resolve(t, "feat", f.root); tg.OldLayout(f.tasksDir) {
		t.Error("a task's worktree is in the old layout")
	}
	// One whose folder is gone is judged by its path all the same.
	gone := task.Target{Task: &task.Task{Name: "gone"}, Members: []*task.Worktree{{Path: filepath.Join(f.tasksDir, "gone", "backend")}}}
	if gone.OldLayout(f.tasksDir) {
		t.Error("a missing worktree under the tasks folder is in the old layout")
	}
}

// ResolveChange finds what Resolve finds, for a command that changes it,
// and refuses a record of the old layout: only wisp migrate changes one.
func TestResolveChangeRefusesTheOldLayout(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	tg, err := task.ResolveChange(f.st, f.tasksDir, "", filepath.Join(f.tasksDir, "feat", "backend"), "")
	if err != nil || tg.Task == nil || tg.Task.Name != "feat" {
		t.Errorf("ResolveChange from feat's folder = %+v, %v; want feat", tg, err)
	}
	_, err = task.ResolveChange(f.st, f.tasksDir, "old", f.root, "")
	codeErr(t, err, errs.Conflict, "backend/old is in the old layout: run wisp migrate first")
}

// A lookup failure says what kind it is, and its text is unchanged.
func TestTargetErrorsHaveCodes(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	look := func(arg string) error {
		_, err := task.Resolve(f.st.DB, f.tasksDir, arg, f.root, "")
		return err
	}
	tests := []struct {
		name string
		arg  string
		code errs.Code
		text string
	}{
		{"no such task", "nosuch", errs.NotFound, "no task called nosuch"},
		{"no such worktree", "a/nosuch", errs.NotFound, "a has no nosuch worktree"},
		{"no such task, slashed", "nosuch/backend", errs.NotFound, "no task called nosuch"},
		{"not in a task", "", errs.NotFound, "you're not in a task; name one"},
		{"old order", "backend/a", errs.Usage, "backend/a is the old order: use a/backend"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { codeErr(t, look(tt.arg), tt.code, tt.text) })
	}
}

// The bare-name lookups that depend on where you are, and on a bare name
// shared by records from the old layout.
func TestBareNameErrorsHaveCodes(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	for _, repo := range []string{"backend", "frontend"} {
		w := &task.Worktree{Name: "dup", Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(f.oldRoot, repo, "dup"), CreatedAt: time.Now().UTC()}
		tasktest.MustAddOldLayout(t, f.st, w)
	}
	look := func(cwd, arg string) error {
		_, err := task.Resolve(f.st.DB, f.tasksDir, arg, cwd, "")
		return err
	}
	codeErr(t, look(f.root, "dup"), errs.Usage, "dup is in more than one repo; use one of: backend/dup, frontend/dup")
	codeErr(t, look(f.root, "frontend"), errs.NotFound, "you're not in a task; name one, as <task>/frontend")
	codeErr(t, look(filepath.Join(f.tasksDir, "a", "backend"), "frontend"), errs.NotFound, "a has no frontend worktree")
}

// TargetOf is a task with its worktrees, the whole task.
func TestTargetOfIsTheWholeTask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	cur, err := task.Current(f.st.DB, filepath.Join(f.tasksDir, "feat"))
	if err != nil {
		t.Fatal(err)
	}
	tg, err := task.TargetOf(f.st.DB, cur)
	if err != nil || tg.Task != cur || len(tg.Members) != 2 || tg.Worktree != nil {
		t.Errorf("TargetOf(feat) = %+v, %v", tg, err)
	}
}
