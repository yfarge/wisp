package task_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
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
	if _, err := qid.ParseOf[qid.Task](string(taskID)); err != nil {
		t.Fatal(err)
	}
	var name, folder, stamp string
	err = st.DB.QueryRow("SELECT name, folder, created_at FROM task WHERE id = ?", string(taskID)).Scan(&name, &folder, &stamp)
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

func TestCreateGivesATaskQidAndDisplayID(t *testing.T) {
	st := testStore(t)
	created := time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC)
	for name, create := range map[string]func(name string) (task.ID, error){
		"Create": func(name string) (task.ID, error) { return task.Create(st.DB, name, "/t/"+name, created) },
		"CreateRecords": func(name string) (task.ID, error) {
			return tasktest.MakeTask(st, name, "/t/"+name, created, "")
		},
	} {
		taskID, err := create(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		id, err := qid.ParseOf[qid.Task](string(taskID))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var display string
		if err := st.DB.QueryRow("SELECT display_id FROM task WHERE id = ?", string(taskID)).Scan(&display); err != nil || display != id.DisplayID() {
			t.Errorf("%s: display_id = %q, %v; want the qid's, %q", name, display, err, id.DisplayID())
		}
		if want := created.Truncate(time.Millisecond); !id.Qid().Time().Equal(want) {
			t.Errorf("%s: the qid's time = %v, want createdAt's millisecond, %v", name, id.Qid().Time(), want)
		}
	}
}

func TestOldLayoutRecordsAreTasksOfTheirOwn(t *testing.T) {
	st := testStore(t)
	b := mustAddOldLayout(t, st, newWorktree("backend", "ENG-1"))
	f := mustAddOldLayout(t, st, newWorktree("frontend", "ENG-1"))
	_, werr := qid.ParseOf[qid.Worktree](string(b.ID))
	_, terr := qid.ParseOf[qid.Task](string(b.TaskID))
	if werr != nil || terr != nil || b.TaskID == f.TaskID {
		t.Errorf("ids = %q/%q and %q/%q, want a worktree and task qid each and two tasks", b.ID, b.TaskID, f.ID, f.TaskID)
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

	got, err := task.ResolveWorktree(st, "backend/ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != w.Repo || got.RepoName != "backend" || got.Path != w.Path ||
		!got.CreatedAt.Equal(w.CreatedAt) || !got.Archived || !got.Adopted || !got.Missing || got.TaskID != w.TaskID {
		t.Errorf("ResolveWorktree = %+v, want %+v", got, w)
	}
}

// insertInTask records a worktree with a member row in memberOf, or none
// when memberOf is empty.
func insertInTask(t *testing.T, st *sqlite.Store, w *task.Worktree, memberOf task.ID) {
	t.Helper()
	row := w.WorktreeRow()
	if err := worktree.Insert(st.DB, &row); err != nil {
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

// A worktree's AddedBy is written through WorktreeRow and read back with
// its task.
func TestAWorktreeCarriesWhoAddedIt(t *testing.T) {
	st := testStore(t)
	id, err := task.Create(st.DB, "A", "/tmp/worktrees/A", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := newWorktree("backend", "x")
	w.Path = "/tmp/worktrees/A/backend"
	w.AddedBy = worktree.AddedBy{Kind: "agent", TaskID: "qid::task:p", Pane: "qid::pane:q"}
	insertInTask(t, st, w, id)
	if got, err := task.Members(st, id); err != nil || len(got) != 1 || got[0].AddedBy != w.AddedBy {
		t.Errorf("Members(A) = %+v, %v; want the worktree, added by %+v", got, err, w.AddedBy)
	}
}

// Which task a worktree is in is task_member's to say.
func TestMembersFollowsTaskMember(t *testing.T) {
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
	insertInTask(t, st, w, b)

	if got, err := task.Members(st, b); err != nil || len(got) != 1 || got[0].ID != w.ID {
		t.Errorf("Members(B) = %v, %v; want the worktree", got, err)
	}
	if got, err := task.Members(st, a); err != nil || len(got) != 0 {
		t.Errorf("Members(A) = %v, %v; want none", got, err)
	}
	got, err := task.ResolveWorktree(st, "backend/x", "")
	if err != nil || got.TaskID != b || got.TaskName != "B" || got.Folder != "/tmp/worktrees/B" || !got.InTask {
		t.Errorf("ResolveWorktree = %+v, %v; want it in task B", got, err)
	}
}

// A worktree with no member row is left out, silently. Nothing wisp writes
// leaves one after migration 15, so the test inserts it directly.
func TestListLeavesOutAWorktreeInNoTask(t *testing.T) {
	st := testStore(t)
	kept := mustAddOldLayout(t, st, newWorktree("backend", "kept"))
	insertInTask(t, st, newWorktree("backend", "x"), "")

	all, err := task.List(st)
	if err != nil || len(all) != 1 || all[0].ID != kept.ID {
		t.Errorf("List = %v, %v; want only backend/kept", all, err)
	}
	if _, err := task.ResolveWorktree(st, "backend/x", ""); err == nil || err.Error() != "worktree 'backend/x' not found" {
		t.Errorf("ResolveWorktree(backend/x) = %v, want worktree 'backend/x' not found", err)
	}
}

func TestDeleteKeepsATaskThatStillHasAMember(t *testing.T) {
	st := testStore(t)
	w := mustAdd(t, st, taskWorktree("backend", "ENG-1"), "/tmp/worktrees/ENG-1")

	gone, err := task.Delete(st.DB, w.TaskID)
	if err != nil || gone {
		t.Fatalf("Delete with a member: gone = %v, %v; want false", gone, err)
	}
	if n := count(t, st, "SELECT COUNT(*) FROM task WHERE id = ?", string(w.TaskID)); n != 1 {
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
	if n := count(t, st, "SELECT COUNT(*) FROM task WHERE id = ?", string(w.TaskID)); n != 0 {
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

func TestCreateRecordsRecordsTheParentOnlyWhenItMakesTheTask(t *testing.T) {
	st := testStore(t)
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	p := tasktest.MustMakeTask(t, st, "P", "/t/P", at, "")
	u := tasktest.MustMakeTask(t, st, "U", "/t/U", at, "")
	c := tasktest.MustMakeTask(t, st, "C", "/t/C", at, p)
	if got, err := task.GetTask(st, c); err != nil || got.ParentID != p {
		t.Fatalf("GetTask(C).ParentID = %v, %v; want %v", got, err, p)
	}
	// C has no worktree, so it reads as not a task; give it one.
	mustAddIn(t, st, c, "C")
	made, err := createRecords(st, asUser, task.NewRecords{TaskID: newTaskID(), Name: "C", Folder: "/t/C", Parent: u, CreatedAt: at, Checked: c})
	if err != nil || made {
		t.Fatalf("CreateRecords joining C = %v, made %v; want C joined, not made", err, made)
	}
	if got, err := task.FindTask(st, "C"); err != nil || got.ParentID != p {
		t.Errorf("FindTask(C).ParentID = %v, %v; want it still %v", got, err, p)
	}
}

func TestCreateRecordsRefusesAParentThatIsntATask(t *testing.T) {
	st := testStore(t)
	ghost := qid.NewOf[qid.Task](time.Now())
	_, err := tasktest.MakeTask(st, "C", "/t/C", time.Now(), ghost)
	want := `parent task "` + string(ghost) + `" doesn't exist`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v; want %q", err, want)
	}
	if n := count(t, st, "SELECT COUNT(*) FROM task"); n != 0 {
		t.Errorf("%d task rows written; want none", n)
	}
}

func TestSetDoneMarksAndClears(t *testing.T) {
	st := testStore(t)
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	id, err := tasktest.MakeTask(st, "C", "/t/C", at, "")
	if err != nil {
		t.Fatal(err)
	}
	done := time.Date(2026, 4, 2, 9, 0, 0, 7, time.UTC)
	if err := task.SetDone(st.DB, id, "merged", done); err != nil {
		t.Fatal(err)
	}
	got, err := task.GetTask(st, id)
	if err != nil || got.DoneReason != "merged" || !got.DoneAt.Equal(done) {
		t.Fatalf("after SetDone: %+v, %v; want merged at %v", got, err, done)
	}
	if err := task.SetDone(st.DB, id, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err = task.GetTask(st, id)
	if err != nil || got.DoneReason != "" || !got.DoneAt.IsZero() {
		t.Errorf("after clearing: %+v, %v; want both zero", got, err)
	}
}

// A new mark replaces the old one, and SetDone leaves the task's other
// fields as they were.
func TestSetDoneReplacesTheMarkAndNothingElse(t *testing.T) {
	st := testStore(t)
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	p, err := tasktest.MakeTask(st, "P", "/t/P", at, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := tasktest.MakeTask(st, "C", "/t/C", at, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := task.SetAbout(st, id, "Ship the fix"); err != nil {
		t.Fatal(err)
	}
	before, err := task.GetTask(st, id)
	if err != nil {
		t.Fatal(err)
	}
	first, second := time.Date(2026, 4, 2, 9, 0, 0, 0, time.UTC), time.Date(2026, 4, 3, 9, 0, 0, 0, time.UTC)
	if err := task.SetDone(st.DB, id, "merged", first); err != nil {
		t.Fatal(err)
	}
	if err := task.SetDone(st.DB, id, "abandoned", second); err != nil {
		t.Fatal(err)
	}
	got, err := task.GetTask(st, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.DoneReason != "abandoned" || !got.DoneAt.Equal(second) {
		t.Errorf("mark = %q at %v; want abandoned at %v", got.DoneReason, got.DoneAt, second)
	}
	got.DoneReason, got.DoneAt = "", time.Time{}
	if *got != *before {
		t.Errorf("after SetDone: %+v; want the rest as before, %+v", *got, *before)
	}
}

// A mark with no time is stamped with the time it's set.
func TestSetDoneWithNoTimeStampsNow(t *testing.T) {
	st := testStore(t)
	id, err := tasktest.MakeTask(st, "C", "/t/C", time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC), "")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if err := task.SetDone(st.DB, id, "merged", time.Time{}); err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	got, err := task.GetTask(st, id)
	if err != nil || got.DoneReason != "merged" || got.DoneAt.Before(before) || got.DoneAt.After(after) {
		t.Errorf("after SetDone with no time: %+v, %v; want merged, stamped between %v and %v", got, err, before, after)
	}
}

func TestSetDoneOnAnUnknownTaskFails(t *testing.T) {
	st := testStore(t)
	unknown := qid.NewOf[qid.Task](time.Now())
	err := task.SetDone(st.DB, unknown, "merged", time.Now())
	if !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("SetDone(unknown) = %v; want an error wrapping sql.ErrNoRows", err)
	}
}

func TestExists(t *testing.T) {
	st := testStore(t)
	id, err := tasktest.MakeTask(st, "C", "/t/C", time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC), "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := task.Exists(st.DB, id); err != nil || !ok {
		t.Errorf("Exists(C) = %v, %v; want true", ok, err)
	}
	if ok, err := task.Exists(st.DB, qid.NewOf[qid.Task](time.Now())); err != nil || ok {
		t.Errorf("Exists(unknown) = %v, %v; want false", ok, err)
	}
}

func TestParentsAndAllReadEveryTask(t *testing.T) {
	st := testStore(t)
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	p, _ := tasktest.MakeTask(st, "P", "/t/P", at, "")
	c, err := tasktest.MakeTask(st, "C", "/t/C", at, p)
	if err != nil {
		t.Fatal(err)
	}
	parents, err := task.Parents(st.DB)
	if err != nil || len(parents) != 1 || parents[c] != p {
		t.Errorf("Parents = %v, %v; want only C -> P", parents, err)
	}
	all, err := task.All(st.DB)
	if err != nil || len(all) != 2 || all[c].ParentID != p || all[p].Name != "P" {
		t.Errorf("All = %+v, %v; want both tasks, C under P", all, err)
	}
}

// mustAddIn gives an existing task a worktree at a path inside its folder.
func mustAddIn(t *testing.T, st *sqlite.Store, taskID task.ID, name string) {
	t.Helper()
	w := newWorktree("backend", name)
	row := w.WorktreeRow()
	if err := worktree.Insert(st.DB, &row); err != nil {
		t.Fatal(err)
	}
	if err := members.Add(st.DB, taskID, row.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAnInvalidNameIsUsage(t *testing.T) {
	err := task.ValidateName("a b")
	if got := errs.CodeOf(err); got != errs.Usage {
		t.Errorf("CodeOf = %q, want usage", got)
	}
	want := "invalid name 'a b': must contain only alphanumeric characters, hyphens, and underscores"
	if err == nil || err.Error() != want {
		t.Errorf("ValidateName(\"a b\") = %v, want %q", err, want)
	}
	if invalid, ok := errors.AsType[*task.InvalidNameError](err); !ok || invalid.Name != "a b" {
		t.Errorf("ValidateName(\"a b\") = %#v, want an *InvalidNameError of a b", err)
	}
}

func TestArchivedNeedsEveryWorktree(t *testing.T) {
	archived := worktree.Worktree{Name: "a", Archived: true}
	other := worktree.Worktree{Name: "b"}
	cases := map[string]struct {
		ws   []worktree.Worktree
		want bool
	}{
		"no worktrees":        {nil, false},
		"one archived of two": {[]worktree.Worktree{archived, other}, false},
		"both archived":       {[]worktree.Worktree{archived, {Name: "b", Archived: true}}, true},
	}
	for name, c := range cases {
		if got := task.Archived(c.ws); got != c.want {
			t.Errorf("%s: Archived = %v, want %v", name, got, c.want)
		}
	}
}

func TestJoinIsAWorktreeInItsTask(t *testing.T) {
	r := worktree.Worktree{ID: "w", RepoName: "backend", Name: "feat", Path: "/tasks/T/backend"}
	inTask := task.Join(r, task.Task{ID: "t", Name: "T", Folder: "/tasks/T"})
	if !inTask.InTask || inTask.TaskID != "t" || inTask.Address() != "T/backend" {
		t.Errorf("in a task: InTask %v, TaskID %q, Address %q; want true, t, T/backend", inTask.InTask, inTask.TaskID, inTask.Address())
	}
	old := task.Join(r, task.Task{ID: "t", Name: "backend/feat", Folder: "/tasks/T/backend"})
	if old.InTask || old.Address() != "backend/feat" {
		t.Errorf("old layout: InTask %v, Address %q; want false, backend/feat", old.InTask, old.Address())
	}
}

func TestInOldLayout(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tasks := filepath.Join(dir, "tasks")
	inside := filepath.Join(tasks, "ENG-1", "backend")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(tasks, link); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		tasksDir, path string
		want           bool
	}{
		"inside the tasks folder":             {tasks, inside, false},
		"outside the tasks folder":            {tasks, filepath.Join(dir, "worktrees", "backend", "feat"), true},
		"no path":                             {tasks, "", true},
		"a symlinked tasks folder":            {link, inside, false},
		"a path through the symlinked folder": {tasks, filepath.Join(link, "ENG-1", "backend"), false},
	}
	for name, c := range cases {
		if got := task.InOldLayout(c.tasksDir, c.path); got != c.want {
			t.Errorf("%s: InOldLayout(%q, %q) = %v, want %v", name, c.tasksDir, c.path, got, c.want)
		}
	}
}

// task reads only its own table: a port block, ports' table, changes
// nothing it reads, and neither Task nor Worktree has a number.
func TestTasksDontReadPortBlocks(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "feat"))
	type reads struct {
		got     *task.Task
		all     map[task.ID]task.Task
		members []*task.Worktree
		listed  []*task.Worktree
	}
	read := func() reads {
		t.Helper()
		got, err := task.GetTask(st, w.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		all, err := task.All(st.DB)
		if err != nil {
			t.Fatal(err)
		}
		members, err := task.Members(st, w.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		listed, err := task.List(st)
		if err != nil {
			t.Fatal(err)
		}
		return reads{got, all, members, listed}
	}
	without := read()
	if _, err := st.DB.Exec("INSERT INTO port_block (task_id, number, assigned_at) VALUES (?, 4, ?)", string(w.TaskID), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if with := read(); !reflect.DeepEqual(with, without) {
		t.Errorf("with a port block the task reads %+v, want %+v as without", with, without)
	}
	for _, v := range []any{task.Task{}, task.Worktree{}} {
		if _, ok := reflect.TypeOf(v).FieldByName("Number"); ok {
			t.Errorf("%T has a Number field; the number is ports'", v)
		}
	}
}
