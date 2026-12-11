package pick

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
)

func TestActivityRollsUpFromStatusFocusAndCommits(t *testing.T) {
	old := now.AddDate(0, 0, -40)
	commits := map[string]time.Time{"/wt/a": old, "/wt/b": now.AddDate(0, 0, -2)}
	commit := func(p string) time.Time { return commits[p] }
	asked := 0
	counting := func(p string) time.Time { asked++; return commit(p) }

	sessionless := &Item{Created: old.AddDate(0, 0, -10), Repos: []Repo{{Worktree: &task.Worktree{Path: "/wt/a", LastActivity: old}}}}
	rollUp(sessionless, now, commit)
	if !sessionless.Dormant || !sessionless.Since().Equal(old) {
		t.Errorf("untouched 40 days: dormant %v, since %v", sessionless.Dormant, sessionless.Since())
	}

	recentCommit := &Item{Repos: []Repo{{Worktree: &task.Worktree{Path: "/wt/b", LastActivity: old}}}}
	rollUp(recentCommit, now, commit)
	if recentCommit.Dormant || !recentCommit.Since().Equal(commits["/wt/b"]) {
		t.Errorf("a commit 2 days ago: dormant %v, since %v", recentCommit.Dormant, recentCommit.Since())
	}

	live := &Item{Live: true, Repos: []Repo{{Worktree: &task.Worktree{Path: "/wt/a", LastActivity: old}}}}
	rollUp(live, now, counting)
	if live.Dormant || asked != 0 {
		t.Errorf("a running session: dormant %v, git asked %d times (want none)", live.Dormant, asked)
	}
}

// git worktree add with worktree.useRelativePaths writes a relative gitdir.
func TestBranchReadsAWorktreeWithARelativeGitdir(t *testing.T) {
	dir := t.TempDir()
	admin := filepath.Join(dir, "repo", ".git", "worktrees", "wt")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "HEAD"), []byte("ref: refs/heads/feat\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(dir, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../repo/.git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := Branch(wt); got != "feat" {
		t.Errorf("Branch = %q, want feat", got)
	}
}

func TestLoadNamesSessionsByTheirTmuxName(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &task.Worktree{Name: "a", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/wt/a", CreatedAt: now}
	tasktest.MustAddOldLayout(t, st, w)
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'the-session')`, w.TaskID, w.TaskID); err != nil {
		t.Fatal(err)
	}
	items, err := Load(st)
	if err != nil || len(items) != 1 || items[0].Key != "the-session" {
		t.Errorf("Load = %+v, %v; want key the-session (task.tmux_name is backend/a)", items, err)
	}
}

func TestLoadReadsEachTasksParentAndOutcome(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := &task.Worktree{Name: "p", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/wt/p", CreatedAt: now}
	c := &task.Worktree{Name: "c", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/wt/c", CreatedAt: now}
	tasktest.MustAddOldLayout(t, st, p)
	tasktest.MustAddOldLayout(t, st, c)
	if _, err := st.DB.Exec(`UPDATE task SET parent_id = ? WHERE id = ?`, p.TaskID, c.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := task.SetAbout(st, c.TaskID, "Ship the fix"); err != nil {
		t.Fatal(err)
	}
	items, err := Load(st)
	if err != nil {
		t.Fatal(err)
	}
	got, abouts := map[task.ID]task.ID{}, map[task.ID]string{}
	for _, it := range items {
		got[it.SessionID], abouts[it.SessionID] = it.ParentID, it.About
	}
	if got[c.TaskID] != p.TaskID || got[p.TaskID] != "" {
		t.Errorf("parents = %v, want c under p and p with none", got)
	}
	if abouts[c.TaskID] != "Ship the fix" || abouts[p.TaskID] != "" {
		t.Errorf("outcomes = %v, want c's Ship the fix and p's none", abouts)
	}
}
