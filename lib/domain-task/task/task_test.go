package task

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func mustCreate(t *testing.T, st *sqlite.Store, w *Worktree) *Worktree {
	t.Helper()
	if err := Create(st.DB, w); err != nil {
		t.Fatalf("Create(%s): %v", w.Qualified(), err)
	}
	return w
}

func TestCreateGivesIdsAndATaskRow(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "ENG-1"))

	if len(w.ID) != 8 || len(w.TaskID) != 8 {
		t.Fatalf("ids = %q / %q, want 8 characters each", w.ID, w.TaskID)
	}
	var name, folder, created string
	err := st.DB.QueryRow("SELECT name, folder, created_at FROM task WHERE id = ?", w.TaskID).Scan(&name, &folder, &created)
	if err != nil {
		t.Fatalf("task row: %v", err)
	}
	if name != "backend/ENG-1" || folder != w.Path || created != sqlite.Stamp(w.CreatedAt) {
		t.Errorf("task row = %q, %q, %q; want backend/ENG-1, %q, its worktree's %q", name, folder, created, w.Path, sqlite.Stamp(w.CreatedAt))
	}
}

func TestCreateRefusesTheSameNameTwiceInOneRepo(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "ENG-1"))
	err := Create(st.DB, newWorktree("backend", "ENG-1"))
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second Create = %v, want an 'already exists' error", err)
	}
}

func TestCreateAllowsTheSameNameInAnotherRepo(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "ENG-1"))
	if err := Create(st.DB, newWorktree("frontend", "ENG-1")); err != nil {
		t.Errorf("Create in another repo: %v", err)
	}
}

func TestResolveQualifiedName(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "ENG-1"))
	want := mustCreate(t, st, newWorktree("frontend", "ENG-1"))

	got, err := Resolve(st, "frontend/ENG-1", "backend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve(frontend/ENG-1) = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNamePrefersTheCurrentRepo(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "ENG-1"))
	want := mustCreate(t, st, newWorktree("frontend", "ENG-1"))

	got, err := Resolve(st, "ENG-1", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve from frontend = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveBareNameFindsTheOnlyMatch(t *testing.T) {
	st := testStore(t)
	want := mustCreate(t, st, newWorktree("backend", "ENG-1"))

	got, err := Resolve(st, "ENG-1", "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID {
		t.Errorf("Resolve = %s, want %s", got.Qualified(), want.Qualified())
	}
}

func TestResolveAmbiguousBareNameListsTheMatches(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("backend", "ENG-1"))
	mustCreate(t, st, newWorktree("frontend", "ENG-1"))

	_, err := Resolve(st, "ENG-1", "")
	if err == nil {
		t.Fatal("Resolve succeeded on an ambiguous name")
	}
	for _, want := range []string{"backend/ENG-1", "frontend/ENG-1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't list %s", err, want)
		}
	}
}

func TestResolveUnknownName(t *testing.T) {
	st := testStore(t)
	_, err := Resolve(st, "nope", "backend")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("Resolve(nope) = %v, want 'not found'", err)
	}
}

func TestResolveReturnsWhatWasCreated(t *testing.T) {
	st := testStore(t)
	w := newWorktree("backend", "ENG-1")
	w.Archived, w.Adopted, w.Missing = true, true, true
	mustCreate(t, st, w)

	got, err := Resolve(st, "backend/ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != w.Repo || got.RepoName != "backend" || got.Path != w.Path ||
		!got.CreatedAt.Equal(w.CreatedAt) || !got.Archived || !got.Adopted || !got.Missing || got.TaskID != w.TaskID {
		t.Errorf("Resolve = %+v, want %+v", got, w)
	}
}

func TestListIsSortedByQualifiedName(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorktree("frontend", "b"))
	mustCreate(t, st, newWorktree("backend", "z"))
	mustCreate(t, st, newWorktree("backend", "a"))

	all, err := List(st)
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

func TestDeleteRemovesTheWorktreeAndItsSession(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "ENG-1"))

	if _, err := Delete(st.DB, w); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(st, "backend/ENG-1", ""); err == nil {
		t.Error("worktree still resolves after Delete")
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM task").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("sessions left after Delete = %d, want 0", n)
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
			err := ValidateName(tt.name)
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
	w := &Worktree{Name: "my-feature", RepoName: "app", TaskName: "my-feature"}
	if got := w.SessionName(); got != "my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "my-feature")
	}
}

func TestArchiveHidesAndResumeBringsBack(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "a"))
	if err := SetArchived(st, w.TaskID, true); err != nil {
		t.Fatal(err)
	}
	got, _ := Resolve(st, "backend/a", "")
	if !got.Archived {
		t.Fatal("not archived")
	}
	if err := SetArchived(st, w.TaskID, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := Resolve(st, "backend/a", ""); got.Archived {
		t.Error("still archived after unarchiving")
	}
}

func TestTouchKeepsTheLatestActivity(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorktree("backend", "a"))
	t1 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := Touch(st, w.TaskID, t1); err != nil {
		t.Fatal(err)
	}
	if err := Touch(st, w.TaskID, t1.Add(-time.Hour)); err != nil { // an older report changes nothing
		t.Fatal(err)
	}
	got, _ := Resolve(st, "backend/a", "")
	if !got.LastActivity.Equal(t1) {
		t.Errorf("LastActivity = %v, want %v", got.LastActivity, t1)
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
		if got := Dormant(now, 30*24*time.Hour, c.live, c.activity, c.commit); got != c.want {
			t.Errorf("%s: Dormant = %v, want %v", c.name, got, c.want)
		}
	}
}
