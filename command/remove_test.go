package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

func TestRemovesOnlyFoldersInsideTheWorktreeDir(t *testing.T) {
	cases := map[string]bool{
		"/home/me/worktrees/backend/feat": true,
		"/home/me/worktrees/backend":      true,
		"/home/me/worktrees":              false,
		"/home/me/worktrees-old/x":        false,
		"/home/me/worktrees/../code/x":    false,
		"/home/me":                        false,
		"":                                false,
	}
	for path, want := range cases {
		if got := insideDir(path, "/home/me/worktrees/"); got != want {
			t.Errorf("insideDir(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestRemoveRefusesToLoseWorkWithoutForce(t *testing.T) {
	if err := refuseRemove("backend/x", 0, 0, nil, false); err != nil {
		t.Errorf("clean: %v", err)
	}
	if err := refuseRemove("backend/x", 3, 2, nil, true); err != nil {
		t.Errorf("forced: %v", err)
	}
	err := refuseRemove("backend/x", 3, 2, nil, false)
	if err == nil || !strings.Contains(err.Error(), "3 uncommitted changes") || !strings.Contains(err.Error(), "2 commits on no remote") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("dirty: %v", err)
	}
	if err := refuseRemove("backend/x", 0, 1, nil, false); err == nil || strings.Contains(err.Error(), "uncommitted") {
		t.Errorf("unpushed only: %v", err)
	}
}

func TestRemoveRefusesWhenGitCantSayWhatWouldBeLost(t *testing.T) {
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := gitUnsaved(broken)
	if err == nil {
		t.Fatal("gitUnsaved on a broken worktree: no error")
	}
	if err := refuseRemove("backend/x", 0, 0, err, false); err == nil || !strings.Contains(err.Error(), "couldn't check") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("refuseRemove = %v", err)
	}
	if err := refuseRemove("backend/x", 0, 0, err, true); err != nil {
		t.Errorf("forced: %v", err)
	}
}

// portBlocks counts the port blocks held for a task.
func portBlocks(t *testing.T, st *sqlite.Store, taskID string) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM port_block WHERE task_id = ?`, taskID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// openTestStore opens an empty database that closes with the test.
func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// addTaskWorktree records a worktree in the task called name, in a folder
// of its own.
func addTaskWorktree(t *testing.T, st *sqlite.Store, repo, name string) *task.Worktree {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tasks", name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
	if err := addRecords(st, w, dir); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestRemovingTheLastWorktreeFreesThePortBlock(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID, Label: w.Qualified(), Path: w.Path}); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, w.TaskID); n != 1 {
		t.Fatalf("%d port blocks after setup began, want 1", n)
	}
	if err := deleteRecords(st, w); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, w.TaskID); n != 0 {
		t.Errorf("%d port blocks left after the task's last worktree went, want 0", n)
	}
}

func TestRemovingOneOfTwoWorktreesKeepsThePortBlock(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	dir := filepath.Dir(a.Path)
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(dir, "frontend")}
	if err := addRecords(st, b, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: a.ID, TaskID: a.TaskID, Label: a.Qualified(), Path: a.Path}); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(st, a); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, a.TaskID); n != 1 {
		t.Errorf("%d port blocks after one of two worktrees went, want the task's 1", n)
	}
}

// setupRunCount counts a worktree's setup runs.
func setupRunCount(t *testing.T, st *sqlite.Store, worktreeID string) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE worktree_id = ?`, worktreeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRemovingAWorktreeDeletesItsSetupRuns(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	dir := filepath.Dir(a.Path)
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(dir, "frontend")}
	if err := addRecords(st, b, dir); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*task.Worktree{a, b} {
		if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID, Label: w.Qualified(), Path: w.Path}); err != nil {
			t.Fatal(err)
		}
	}
	// Deleting the worktree row would cascade to its runs, so this fails the
	// remove unless the runs were deleted first, through runs.DeleteFor.
	if _, err := st.DB.Exec(`CREATE TRIGGER runs_left_behind BEFORE DELETE ON worktree
		WHEN EXISTS (SELECT 1 FROM setup_run WHERE worktree_id = OLD.id)
		BEGIN SELECT RAISE(ABORT, 'runs left behind'); END`); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(st, a); err != nil {
		t.Fatal(err)
	}
	if n := setupRunCount(t, st, a.ID); n != 0 {
		t.Errorf("removed worktree has %d runs, want 0", n)
	}
	if n := setupRunCount(t, st, b.ID); n != 1 {
		t.Errorf("the other worktree has %d runs, want 1", n)
	}
}

func TestDeleteRecordsKeepsEverythingWhenAPartFails(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID, Label: w.Qualified(), Path: w.Path}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_session_delete BEFORE DELETE ON session
		BEGIN SELECT RAISE(ABORT, 'test'); END`); err != nil {
		t.Fatal(err)
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(query, w.TaskID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	counts := func() [4]int {
		return [4]int{
			setupRunCount(t, st, w.ID),
			count(`SELECT COUNT(*) FROM worktree WHERE task_id = ?`),
			count(`SELECT COUNT(*) FROM task WHERE id = ?`),
			portBlocks(t, st, w.TaskID),
		}
	}
	before := counts()
	if before != [4]int{1, 1, 1, 1} {
		t.Fatalf("setup: run, worktree, task, port block counts = %v", before)
	}
	err := deleteRecords(st, w)
	if err == nil || !strings.Contains(err.Error(), "test") {
		t.Fatalf("deleteRecords error = %v, want one containing 'test'", err)
	}
	if after := counts(); after != before {
		t.Errorf("counts after the failure = %v, want %v", after, before)
	}
}
