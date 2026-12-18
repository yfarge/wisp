package worktree

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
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

func mustInsert(t *testing.T, st *sqlite.Store, w *Worktree) *Worktree {
	t.Helper()
	if err := Insert(st.DB, w); err != nil {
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
	mustInsert(t, st, newWorktree("backend", "cache-tab"))
	want := mustInsert(t, st, newWorktree("frontend", "cache-tab"))

	got, err := Resolve(st.DB, "frontend/cache-tab", "backend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve(frontend/cache-tab) = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNamePrefersTheCurrentRepo(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "cache-tab"))
	want := mustInsert(t, st, newWorktree("frontend", "cache-tab"))

	got, err := Resolve(st.DB, "cache-tab", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve from frontend = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNameFindsTheOnlyMatch(t *testing.T) {
	st := testStore(t)
	want := mustInsert(t, st, newWorktree("backend", "cache-tab"))

	got, err := Resolve(st.DB, "cache-tab", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveAmbiguousBareNameListsTheMatches(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "cache-tab"))
	mustInsert(t, st, newWorktree("frontend", "cache-tab"))

	_, err := Resolve(st.DB, "cache-tab", "")
	want := "'cache-tab' is in more than one repo; use one of: backend/cache-tab, frontend/cache-tab"
	if err == nil || err.Error() != want {
		t.Errorf("Resolve(cache-tab) = %v, want %q", err, want)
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

	got, err := ForIDs(st.DB, []ID{a.ID, c.ID, "unknown1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[a.ID] != *a || got[c.ID] != *c {
		t.Errorf("ForIDs = %+v, want only %s and %s", got, a.Qualified(), c.Qualified())
	}
	if _, ok := got["unknown1"]; ok {
		t.Error("ForIDs has an entry for an unknown id")
	}

	two, err := ForIDs(st.DB, []ID{a.ID, c.ID})
	if err != nil || len(two) != 2 || two[a.ID] != *a || two[c.ID] != *c {
		t.Errorf("ForIDs of two ids = %+v, %v; want %s and %s", two, err, a.Qualified(), c.Qualified())
	}

	none, err := ForIDs(st.DB, nil)
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("ForIDs(nil) = %v, %v; want an empty map and no error", none, err)
	}
}

func TestRecorded(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "cache-tab"))

	cases := []struct {
		repo, name string
		want       bool
	}{
		{w.Repo, "cache-tab", true},
		{w.Repo, "fix-login", false},
		{"github.com/acme/frontend", "cache-tab", false},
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
	w := mustInsert(t, st, newWorktree("backend", "cache-tab"))

	other := qidtest.ID[qid.Worktree](1)
	cases := []struct {
		what                 string
		repo, repoName, name string
		exceptID             ID
		want                 bool
	}{
		{"the same repo and name, another id", w.Repo, "backend", "cache-tab", other, true},
		{"the same id", w.Repo, "backend", "cache-tab", w.ID, false},
		{"an empty repo, the same repo_name", "", "backend", "cache-tab", other, true},
		{"another name", w.Repo, "backend", "fix-login", other, false},
		{"another repo", "github.com/acme/frontend", "frontend", "cache-tab", other, false},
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
	mustInsert(t, st, newWorktree("backend", "cache-tab"))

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

func TestByDisplayIDFindsTheWorktree(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "feat"))
	got, err := ByDisplayID(st.DB, w.ID.DisplayID())
	if err != nil || got != w.ID {
		t.Errorf("ByDisplayID = %q, %v; want %s", got, err, w.ID)
	}
	if got, err := ByDisplayID(st.DB, "zzzzzzzz"); err != nil || got != "" {
		t.Errorf("ByDisplayID of no worktree = %q, %v; want none", got, err)
	}
}

// InRepo on a database that fails returns its error, not "no such repo".
func TestInRepoReturnsTheDatabasesError(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := InRepo(st.DB, "backend"); err == nil || !strings.Contains(err.Error(), "sql: database is closed") {
		t.Errorf("InRepo on a closed store: %v, want sql: database is closed", err)
	}
}
