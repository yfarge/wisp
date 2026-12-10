package worktree

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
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

func newWorktree(repoName, name string) *Worktree {
	return &Worktree{
		Name:      name,
		Repo:      "github.com/acme/" + repoName,
		RepoName:  repoName,
		Path:      "/tmp/worktrees/" + repoName + "/" + name,
		CreatedAt: time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC),
	}
}

// legacyTask inserts a task row for Insert's legacyTaskID, which
// worktree.task_id names until migration 15 drops the column. It is the
// only place these tests touch task_id.
func legacyTask(t *testing.T, st *sqlite.Store) string {
	t.Helper()
	id := qid.NewDisplayID()
	if _, err := st.DB.Exec("INSERT INTO task (id, name, folder, created_at) VALUES (?, ?, ?, ?)",
		id, "task-"+id, "/tmp/tasks/"+id, sqlite.Stamp(time.Now())); err != nil {
		t.Fatal(err)
	}
	return id
}

func mustInsert(t *testing.T, st *sqlite.Store, w *Worktree) *Worktree {
	t.Helper()
	if err := Insert(st.DB, w, legacyTask(t, st)); err != nil {
		t.Fatalf("Insert(%s): %v", w.Qualified(), err)
	}
	return w
}

func mustResolve(t *testing.T, st *sqlite.Store, name string) Worktree {
	t.Helper()
	w, err := Resolve(st.DB, name, "")
	if err != nil {
		t.Fatalf("Resolve(%s): %v", name, err)
	}
	return w
}

func TestListIsSortedByQualifiedName(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("frontend", "b"))
	mustInsert(t, st, newWorktree("backend", "z"))
	mustInsert(t, st, newWorktree("backend", "a"))

	all, err := List(st.DB)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range all {
		got = append(got, w.Qualified())
	}
	if strings.Join(got, ",") != "backend/a,backend/z,frontend/b" {
		t.Errorf("List = %v", got)
	}
}

func TestResolveQualifiedName(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "ENG-1"))
	want := mustInsert(t, st, newWorktree("frontend", "ENG-1"))

	got, err := Resolve(st.DB, "frontend/ENG-1", "backend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve(frontend/ENG-1) = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNamePrefersTheCurrentRepo(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "ENG-1"))
	want := mustInsert(t, st, newWorktree("frontend", "ENG-1"))

	got, err := Resolve(st.DB, "ENG-1", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve from frontend = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNameFindsTheOnlyMatch(t *testing.T) {
	st := testStore(t)
	want := mustInsert(t, st, newWorktree("backend", "ENG-1"))

	got, err := Resolve(st.DB, "ENG-1", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveAmbiguousBareNameListsTheMatches(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "ENG-1"))
	mustInsert(t, st, newWorktree("frontend", "ENG-1"))

	_, err := Resolve(st.DB, "ENG-1", "")
	want := "'ENG-1' is in more than one repo; use one of: backend/ENG-1, frontend/ENG-1"
	if err == nil || err.Error() != want {
		t.Errorf("Resolve(ENG-1) = %v, want %q", err, want)
	}
}

func TestResolveUnknownName(t *testing.T) {
	st := testStore(t)
	for _, name := range []string{"nope", "backend/nope"} {
		_, err := Resolve(st.DB, name, "backend")
		want := "worktree '" + name + "' not found"
		if err == nil || err.Error() != want {
			t.Errorf("Resolve(%s) = %v, want %q", name, err, want)
		}
	}
}

func TestForIDsReadsOnlyTheNamedWorktrees(t *testing.T) {
	st := testStore(t)
	a := newWorktree("backend", "a")
	a.Archived, a.Adopted, a.Missing = true, true, true
	mustInsert(t, st, a)
	mustInsert(t, st, newWorktree("backend", "b"))
	c := mustInsert(t, st, newWorktree("frontend", "c"))

	got, err := ForIDs(st.DB, []string{a.ID, c.ID, "unknown1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[a.ID] != *a || got[c.ID] != *c {
		t.Errorf("ForIDs = %+v, want only %s and %s", got, a.Qualified(), c.Qualified())
	}
	if _, ok := got["unknown1"]; ok {
		t.Error("ForIDs has an entry for an unknown id")
	}

	none, err := ForIDs(st.DB, nil)
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("ForIDs(nil) = %v, %v; want an empty map and no error", none, err)
	}
}

func TestRecorded(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "ENG-1"))

	cases := []struct {
		repo, name string
		want       bool
	}{
		{w.Repo, "ENG-1", true},
		{w.Repo, "ENG-2", false},
		{"github.com/acme/frontend", "ENG-1", false},
	}
	for _, c := range cases {
		got, err := Recorded(st.DB, c.repo, c.name)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("Recorded(%s, %s) = %v, want %v", c.repo, c.name, got, c.want)
		}
	}
}

func TestNameTakenFollowsTheRenameRule(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "ENG-1"))

	cases := []struct {
		what                           string
		repo, repoName, name, exceptID string
		want                           bool
	}{
		{"the same repo and name, another id", w.Repo, "backend", "ENG-1", "other123", true},
		{"the same id", w.Repo, "backend", "ENG-1", w.ID, false},
		{"an empty repo, the same repo_name", "", "backend", "ENG-1", "other123", true},
		{"another name", w.Repo, "backend", "ENG-2", "other123", false},
		{"another repo", "github.com/acme/frontend", "frontend", "ENG-1", "other123", false},
	}
	for _, c := range cases {
		got, err := NameTaken(st.DB, c.repo, c.repoName, c.name, c.exceptID)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: NameTaken = %v, want %v", c.what, got, c.want)
		}
	}
}

func TestInRepo(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "ENG-1"))

	for repoName, want := range map[string]bool{"backend": true, "frontend": false} {
		got, err := InRepo(st.DB, repoName)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("InRepo(%s) = %v, want %v", repoName, got, want)
		}
	}
}
