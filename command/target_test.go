package command

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// targetFixture is a database with tasks in a tasks folder whose worktree
// folders exist (each with a lib folder), and a record from the old layout
// under the old root.
type targetFixture struct {
	st   *sqlite.Store
	cfg  *config.Config
	root string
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
	f := &targetFixture{st: st, root: root, cfg: &config.Config{
		TasksDir: filepath.Join(root, "tasks"),
		OldRoot:  filepath.Join(root, "old"),
	}}
	for name, repos := range tasks {
		folder := filepath.Join(f.cfg.TasksDir, name)
		for _, r := range repos {
			w := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r), CreatedAt: time.Now().UTC()}
			if err := addRecords(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(w.Path, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := &task.Worktree{Name: "old", Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(f.cfg.OldRoot, "backend", "old"), CreatedAt: time.Now().UTC()}
	if err := saveOldLayout(st)(old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(old.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *targetFixture) resolve(t *testing.T, arg, cwd string) target {
	t.Helper()
	tg, err := resolveTarget(f.st, f.cfg, arg, cwd)
	if err != nil {
		t.Fatalf("resolveTarget(%q) from %s: %v", arg, cwd, err)
	}
	return tg
}

func (f *targetFixture) refused(t *testing.T, arg, cwd, want string) {
	t.Helper()
	if _, err := resolveTarget(f.st, f.cfg, arg, cwd); err == nil || err.Error() != want {
		t.Errorf("resolveTarget(%q) from %s: %v, want %q", arg, cwd, err, want)
	}
}

func TestATasksNameIsTheWholeTask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "feat", f.root)
	if tg.Task == nil || tg.Task.Name != "feat" || len(tg.Members) != 2 || tg.Worktree != nil {
		t.Errorf("feat: %+v", tg)
	}
}

func TestTaskSlashRepoIsOneWorktree(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "feat/frontend", f.root)
	if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree == nil || tg.Worktree.RepoName != "frontend" || len(tg.Members) != 2 {
		t.Errorf("feat/frontend: %+v", tg)
	}
}

func TestABareRepoWorksInsideATask(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}})
	tg := f.resolve(t, "backend", filepath.Join(f.cfg.TasksDir, "feat", "backend", "lib"))
	if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree == nil || tg.Worktree.RepoName != "backend" {
		t.Errorf("backend from inside feat: %+v", tg)
	}
	// From another repo's worktree in the same task too.
	tg = f.resolve(t, "backend", filepath.Join(f.cfg.TasksDir, "feat", "frontend"))
	if tg.Worktree == nil || tg.Worktree.RepoName != "backend" {
		t.Errorf("backend from feat/frontend: %+v", tg)
	}
}

func TestNoNameIsTheTaskYoureIn(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend", "frontend"}, "other": {"backend"}})
	for _, cwd := range []string{
		filepath.Join(f.cfg.TasksDir, "feat"),
		filepath.Join(f.cfg.TasksDir, "feat", "backend", "lib"),
	} {
		tg := f.resolve(t, "", cwd)
		if tg.Task == nil || tg.Task.Name != "feat" || tg.Worktree != nil || len(tg.Members) != 2 {
			t.Errorf("from %s: %+v", cwd, tg)
		}
	}
	if _, err := resolveTarget(f.st, f.cfg, "", f.root); err == nil {
		t.Error("outside every task: no error")
	}
}

// The current folder is found with symlinks resolved on both sides.
func TestTheTaskYoureInIsFoundThroughASymlink(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(f.cfg.TasksDir, link); err != nil {
		t.Fatal(err)
	}
	cur, err := currentTask(f.st, f.cfg, filepath.Join(link, "feat", "backend", "lib"))
	if err != nil || cur.Name != "feat" {
		t.Errorf("through a link: %v, %v", cur, err)
	}
	// And the other way round: the tasks folder named through the link.
	f.cfg.TasksDir = link
	tg := f.resolve(t, "backend", filepath.Join(f.root, "tasks", "feat", "backend"))
	if tg.Worktree == nil {
		t.Fatalf("tasks folder through a link: %+v", tg)
	}
	if isOldLayout(f.cfg, tg.Worktree) {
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
	f.refused(t, "backend", filepath.Join(f.cfg.TasksDir, "feat"), "feat has no backend worktree")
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
		if !isOldLayout(f.cfg, tg.Members[0]) {
			t.Errorf("%s isn't in the old layout", arg)
		}
		if err := refuseOldLayout(f.cfg, tg); err == nil || err.Error() != "backend/old is in the old layout: run wisp migrate first" {
			t.Errorf("%s: gate said %v", arg, err)
		}
	}
	tg := f.resolve(t, "feat", f.root)
	if isOldLayout(f.cfg, tg.Members[0]) || refuseOldLayout(f.cfg, tg) != nil {
		t.Error("a task's worktree is in the old layout")
	}
	// One whose folder is gone is judged by its path all the same.
	gone := &task.Worktree{Path: filepath.Join(f.cfg.TasksDir, "gone", "backend")}
	if isOldLayout(f.cfg, gone) {
		t.Error("a missing worktree under the tasks folder is in the old layout")
	}
}

// A lookup failure says what kind it is, and its text is unchanged.
func TestTargetErrorsHaveCodes(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	// "" names the task you're in; outside every task and any tmux
	// session there is none.
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	tests := []struct {
		name string
		look func() error
		code errs.Code
		text string
	}{
		{"no such task", func() error { _, err := lookupTarget(f.st, f.cfg, "nosuch"); return err }, errs.NotFound, "no task called nosuch"},
		{"no such worktree", func() error { _, err := lookupTarget(f.st, f.cfg, "a/nosuch"); return err }, errs.NotFound, "a has no nosuch worktree"},
		{"no such task, slashed", func() error { _, err := lookupTarget(f.st, f.cfg, "nosuch/backend"); return err }, errs.NotFound, "no task called nosuch"},
		{"not in a task", func() error { _, err := lookupTarget(f.st, f.cfg, ""); return err }, errs.NotFound, "you're not in a task; name one"},
		{"old order", func() error { _, err := lookupTarget(f.st, f.cfg, "backend/a"); return err }, errs.Usage, "backend/a is the old order: use a/backend"},
		{"old layout", func() error { _, err := lookupChange(f.st, f.cfg, "old"); return err }, errs.Conflict, "backend/old is in the old layout: run wisp migrate first"},
		{"two worktrees", func() error { _, err := lookupWorktree(f.st, f.cfg, "two"); return err }, errs.Usage, "two has more than one worktree; name one, as two/backend"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { codeErr(t, tt.look(), tt.code, tt.text) })
	}
}

// The bare-name lookups that depend on where you are, and on a bare name
// shared by records from the old layout.
func TestBareNameErrorsHaveCodes(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	for _, repo := range []string{"backend", "frontend"} {
		w := &task.Worktree{Name: "dup", Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(f.cfg.OldRoot, repo, "dup"), CreatedAt: time.Now().UTC()}
		if err := saveOldLayout(f.st)(w); err != nil {
			t.Fatal(err)
		}
	}
	look := func(cwd, arg string) error {
		t.Chdir(cwd)
		_, err := lookupTarget(f.st, f.cfg, arg)
		return err
	}
	codeErr(t, look(f.root, "dup"), errs.Usage, "dup is in more than one repo; use one of: backend/dup, frontend/dup")
	codeErr(t, look(f.root, "frontend"), errs.NotFound, "you're not in a task; name one, as <task>/frontend")
	codeErr(t, look(filepath.Join(f.cfg.TasksDir, "a", "backend"), "frontend"), errs.NotFound, "a has no frontend worktree")
}
