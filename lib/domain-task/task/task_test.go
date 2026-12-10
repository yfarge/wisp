package task_test

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

func testStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func newWorktree(repoName, name string) *task.Worktree {
	return &task.Worktree{
		Name:      name,
		Repo:      "github.com/acme/" + repoName,
		RepoName:  repoName,
		Path:      "/tmp/worktrees/" + repoName + "/" + name,
		CreatedAt: time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC),
	}
}

// mustAdd records w in its task, with folder as the task's folder, as wisp
// add does without the session.
func mustAdd(t *testing.T, st *sqlite.Store, w *task.Worktree, folder string) *task.Worktree {
	t.Helper()
	return tasktest.MustAdd(t, st, w, folder)
}

// mustAddOldLayout records w as a task of its own, as wisp import does
// without the session.
func mustAddOldLayout(t *testing.T, st *sqlite.Store, w *task.Worktree) *task.Worktree {
	t.Helper()
	return tasktest.MustAddOldLayout(t, st, w)
}

func count(t *testing.T, st *sqlite.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateGivesAnIDAndATaskRow(t *testing.T) {
	st := testStore(t)
	created := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	taskID, err := task.Create(st.DB, "backend/ENG-1", "/tmp/worktrees/backend/ENG-1", created)
	if err != nil {
		t.Fatal(err)
	}
	if len(taskID) != 8 {
		t.Fatalf("task id = %q, want 8 characters", taskID)
	}
	var name, folder, stamp string
	err = st.DB.QueryRow("SELECT name, folder, created_at FROM task WHERE id = ?", taskID).Scan(&name, &folder, &stamp)
	if err != nil {
		t.Fatalf("task row: %v", err)
	}
	if name != "backend/ENG-1" || folder != "/tmp/worktrees/backend/ENG-1" || stamp != sqlite.Stamp(created) {
		t.Errorf("task row = %q, %q, %q; want backend/ENG-1, its folder, %q", name, folder, stamp, sqlite.Stamp(created))
	}
	if n := count(t, st, "SELECT COUNT(*) FROM worktree"); n != 0 {
		t.Errorf("Create wrote %d worktree rows, want none", n)
	}
}

func TestOldLayoutRecordsAreTasksOfTheirOwn(t *testing.T) {
	st := testStore(t)
	b := mustAddOldLayout(t, st, newWorktree("backend", "ENG-1"))
	f := mustAddOldLayout(t, st, newWorktree("frontend", "ENG-1"))
	if len(b.ID) != 8 || len(b.TaskID) != 8 || b.TaskID == f.TaskID {
		t.Errorf("ids = %q/%q and %q/%q, want 8 characters each and two tasks", b.ID, b.TaskID, f.ID, f.TaskID)
	}
	if b.TaskName != "backend/ENG-1" || b.Folder != b.Path || b.InTask {
		t.Errorf("backend = %+v, want task backend/ENG-1 at its own path", b)
	}
}

func TestResolveReturnsWhatWasCreated(t *testing.T) {
	st := testStore(t)
	w := newWorktree("backend", "ENG-1")
	w.Archived, w.Adopted, w.Missing = true, true, true
	mustAddOldLayout(t, st, w)

	got, err := task.Resolve(st, "backend/ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != w.Repo || got.RepoName != "backend" || got.Path != w.Path ||
		!got.CreatedAt.Equal(w.CreatedAt) || !got.Archived || !got.Adopted || !got.Missing || got.TaskID != w.TaskID {
		t.Errorf("Resolve = %+v, want %+v", got, w)
	}
}

// insertInTask records a worktree whose worktree.task_id names
// legacyTaskID, with a member row in memberOf, or none when memberOf is
// empty.
func insertInTask(t *testing.T, st *sqlite.Store, w *task.Worktree, legacyTaskID, memberOf string) {
	t.Helper()
	row := w.WorktreeRow()
	if err := worktree.Insert(st.DB, &row, legacyTaskID); err != nil {
		t.Fatal(err)
	}
	w.ID = row.ID
	if memberOf == "" {
		return
	}
	if err := members.Add(st.DB, memberOf, row.ID); err != nil {
		t.Fatal(err)
	}
}

// Which task a worktree is in is task_member's to say; worktree.task_id
// is only written until migration 15 drops it.
func TestMembersFollowsTaskMemberNotWorktreeTaskID(t *testing.T) {
	st := testStore(t)
	a, err := task.Create(st.DB, "A", "/tmp/worktrees/A", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, err := task.Create(st.DB, "B", "/tmp/worktrees/B", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := newWorktree("backend", "x")
	w.Path = "/tmp/worktrees/B/backend"
	insertInTask(t, st, w, a, b)

	if got, err := task.Members(st, b); err != nil || len(got) != 1 || got[0].ID != w.ID {
		t.Errorf("Members(B) = %v, %v; want the worktree", got, err)
	}
	if got, err := task.Members(st, a); err != nil || len(got) != 0 {
		t.Errorf("Members(A) = %v, %v; want none", got, err)
	}
	got, err := task.Resolve(st, "backend/x", "")
	if err != nil || got.TaskID != b || got.TaskName != "B" || got.Folder != "/tmp/worktrees/B" || !got.InTask {
		t.Errorf("Resolve = %+v, %v; want it in task B", got, err)
	}
}

// Until migration 15 gives each worktree a member row, one with none (left
// by a build from the middle of the move to task_member) is left out, and
// logged.
func TestListLeavesOutAWorktreeInNoTask(t *testing.T) {
	var logged bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	st := testStore(t)
	kept := mustAddOldLayout(t, st, newWorktree("backend", "kept"))
	insertInTask(t, st, newWorktree("backend", "x"), kept.TaskID, "")

	all, err := task.List(st)
	if err != nil || len(all) != 1 || all[0].ID != kept.ID {
		t.Errorf("List = %v, %v; want only backend/kept", all, err)
	}
	if _, err := task.Resolve(st, "backend/x", ""); err == nil || err.Error() != "worktree 'backend/x' not found" {
		t.Errorf("Resolve(backend/x) = %v, want worktree 'backend/x' not found", err)
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "backend/x") || !strings.Contains(lines[1], "backend/x") {
		t.Errorf("logged:\n%s\nwant one line naming backend/x for List and one for Resolve", logged.String())
	}
}

func TestDeleteKeepsATaskThatStillHasAMember(t *testing.T) {
	st := testStore(t)
	w := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")

	gone, err := task.Delete(st.DB, w.TaskID)
	if err != nil || gone {
		t.Fatalf("Delete with a member: gone = %v, %v; want false", gone, err)
	}
	if n := count(t, st, "SELECT COUNT(*) FROM task WHERE id = ?", w.TaskID); n != 1 {
		t.Fatalf("tasks after Delete with a member = %d, want the task kept", n)
	}
	if err := members.Remove(st.DB, w.ID); err != nil {
		t.Fatal(err)
	}
	if err := worktree.Delete(st.DB, w.ID); err != nil {
		t.Fatal(err)
	}
	gone, err = task.Delete(st.DB, w.TaskID)
	if err != nil || !gone {
		t.Fatalf("Delete with no members: gone = %v, %v; want true", gone, err)
	}
	if n := count(t, st, "SELECT COUNT(*) FROM task WHERE id = ?", w.TaskID); n != 0 {
		t.Errorf("tasks after Delete = %d, want 0", n)
	}
}

func TestValidateName(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"my-feature", true},
		{"feature_123", true},
		{"UPPERCASE", true},
		{"a", true},
		{"_internal", true},
		{"-flag", true},
		{"has spaces", false},
		{"has/slash", false},
		{"has.dot", false},
		{"", false},
		{"has:colon", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := task.ValidateName(tt.name)
			if tt.valid && err != nil {
				t.Errorf("ValidateName(%q) unexpected error: %v", tt.name, err)
			}
			if !tt.valid && err == nil {
				t.Errorf("ValidateName(%q) expected error, got nil", tt.name)
			}
		})
	}
}

func TestSessionNameIsTheTasks(t *testing.T) {
	w := &task.Worktree{Name: "my-feature", RepoName: "app", TaskName: "my-feature"}
	if got := w.SessionName(); got != "my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "my-feature")
	}
}

func TestDormantMeansNoSessionAndNothingFor30Days(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -31), now.AddDate(0, 0, -3)
	cases := []struct {
		name             string
		live             bool
		activity, commit time.Time
		want             bool
	}{
		{"untouched and no session", false, old, old, true},
		{"a session keeps it awake", true, old, old, false},
		{"recent activity", false, recent, old, false},
		{"a recent commit", false, old, recent, false},
		{"never touched, old commit", false, time.Time{}, old, true},
		{"nothing known", false, time.Time{}, time.Time{}, false},
	}
	for _, c := range cases {
		if got := task.Dormant(now, 30*24*time.Hour, c.live, c.activity, c.commit); got != c.want {
			t.Errorf("%s: Dormant = %v, want %v", c.name, got, c.want)
		}
	}
}
