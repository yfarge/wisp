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
			if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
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

// The resolution itself is task.Resolve's, tested in domain-task; these
// are the command's wrappers: the old-layout gate, one worktree, and the
// current folder.
func TestTheOldLayoutGateNamesTheTarget(t *testing.T) {
	f := newTargetFixture(t, map[string][]string{"feat": {"backend"}})
	old, err := lookupTarget(f.st, f.cfg, "backend/old")
	if err != nil {
		t.Fatal(err)
	}
	codeErr(t, refuseOldLayout(f.cfg, old), errs.Conflict, "backend/old is in the old layout: run wisp migrate first")
	feat, err := lookupTarget(f.st, f.cfg, "feat")
	if err != nil {
		t.Fatal(err)
	}
	if err := refuseOldLayout(f.cfg, feat); err != nil {
		t.Errorf("feat: %v", err)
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
