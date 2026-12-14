package command

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// targetFixture is a database with tasks in a tasks folder whose worktree
// folders exist (each with a lib folder), and a record from the old layout
// under the old root.
type targetFixture struct {
	st      *sqlite.Store
	cfg     taskconfig.Section
	oldRoot string
	root    string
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
	f := &targetFixture{st: st, root: root, cfg: taskconfig.Section{TasksDir: filepath.Join(root, "tasks")},
		oldRoot: filepath.Join(root, "old")}
	for name, repos := range tasks {
		folder := filepath.Join(f.cfg.TasksDir, name)
		for _, r := range repos {
			w := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r), CreatedAt: time.Now().UTC()}
			if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(w.Path, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := &task.Worktree{Name: "old", Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(f.oldRoot, "backend", "old"), CreatedAt: time.Now().UTC()}
	if err := saveOldLayout(st)(old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(old.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// The resolution itself is task.Resolve's, tested in domain-task; these
// are the command's wrappers: the old-layout gate, one worktree, and the
// current folder.
func TestTheOldLayoutGateNamesTheTarget(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	old, err := lookupTarget(f.st, f.cfg, "backend/old")
	if err != nil {
		t.Fatal(err)
	}
	codeErr(t, old.RefuseOldLayout(f.cfg.TasksDir), errs.Conflict, "backend/old is in the old layout: run wisp migrate first")
	feat, err := lookupTarget(f.st, f.cfg, "feat")
	if err != nil {
		t.Fatal(err)
	}
	if err := feat.RefuseOldLayout(f.cfg.TasksDir); err != nil {
		t.Errorf("feat: %v", err)
	}
}

// lookedUp looks arg up (lookupTarget), then checks the target with
// check.
func lookedUp(f *targetFixture, arg string, check func(target) error) error {
	t, err := lookupTarget(f.st, f.cfg, arg)
	if err != nil {
		return err
	}
	return check(t)
}

// What the wrappers add to task.Resolve, whose own errors are tested in
// domain-task: the old-layout gate, one worktree, and no name read from
// the current folder, with no tmux session outside tmux.
func TestTheWrappersErrorsHaveCodes(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Chdir(f.root)
	tests := []struct {
		name string
		look func() error
		code errs.Code
		text string
	}{
		{"old layout", func() error {
			return lookedUp(f, "old", func(t target) error { return t.RefuseOldLayout(f.cfg.TasksDir) })
		},
			errs.Conflict, "backend/old is in the old layout: run wisp migrate first"},
		{"two worktrees", func() error { return lookedUp(f, "two", func(t target) error { _, err := t.One(); return err }) },
			errs.Usage, "two has more than one worktree; name one, as two/backend"},
		{"not in a task", func() error { _, err := lookupTarget(f.st, f.cfg, ""); return err }, errs.NotFound, "you're not in a task; name one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { codeErr(t, tt.look(), tt.code, tt.text) })
	}
}

// lookupTarget reads the current folder: no name is the task it's in,
// and a bare repo is that task's worktree.
func TestLookupTargetReadsTheCurrentFolder(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"a": {"backend"}, "two": {"backend", "frontend"}})
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Chdir(filepath.Join(f.cfg.TasksDir, "two", "frontend"))
	if tg, err := lookupTarget(f.st, f.cfg, ""); err != nil || tg.Task.Name != "two" || tg.Worktree != nil {
		t.Errorf("no name from two/frontend: %+v, %v; want two", tg, err)
	}
	if tg, err := lookupTarget(f.st, f.cfg, "backend"); err != nil || tg.Name() != "two/backend" {
		t.Errorf("backend from two/frontend: %+v, %v; want two/backend", tg, err)
	}
}
