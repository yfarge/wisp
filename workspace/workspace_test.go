package workspace

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func newWorkspace(repoName, name string) *Workspace {
	return &Workspace{
		Name:         name,
		Repo:         "github.com/acme/" + repoName,
		RepoName:     repoName,
		WorktreePath: "/tmp/worktrees/" + repoName + "/" + name,
		CreatedAt:    time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC),
	}
}

func mustCreate(t *testing.T, st *store.Store, w *Workspace) *Workspace {
	t.Helper()
	if err := Create(st, w); err != nil {
		t.Fatalf("Create(%s): %v", w.Qualified(), err)
	}
	return w
}

func TestCreateGivesIdsAndASessionRow(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "ENG-1"))

	if len(w.ID) != 8 || len(w.SessionID) != 8 {
		t.Fatalf("ids = %q / %q, want 8 characters each", w.ID, w.SessionID)
	}
	var tmuxName, folder string
	err := st.DB.QueryRow("SELECT tmux_name, folder FROM sessions WHERE id = ?", w.SessionID).Scan(&tmuxName, &folder)
	if err != nil {
		t.Fatalf("session row: %v", err)
	}
	if tmuxName != "backend/ENG-1" || folder != w.WorktreePath {
		t.Errorf("session row = %q, %q; want backend/ENG-1, %q", tmuxName, folder, w.WorktreePath)
	}
}

func TestCreateRefusesTheSameNameTwiceInOneRepo(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorkspace("backend", "ENG-1"))
	err := Create(st, newWorkspace("backend", "ENG-1"))
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second Create = %v, want an 'already exists' error", err)
	}
}

func TestCreateAllowsTheSameNameInAnotherRepo(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorkspace("backend", "ENG-1"))
	if err := Create(st, newWorkspace("frontend", "ENG-1")); err != nil {
		t.Errorf("Create in another repo: %v", err)
	}
}

func TestResolveQualifiedName(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorkspace("backend", "ENG-1"))
	want := mustCreate(t, st, newWorkspace("frontend", "ENG-1"))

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
	mustCreate(t, st, newWorkspace("backend", "ENG-1"))
	want := mustCreate(t, st, newWorkspace("frontend", "ENG-1"))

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
	want := mustCreate(t, st, newWorkspace("backend", "ENG-1"))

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
	mustCreate(t, st, newWorkspace("backend", "ENG-1"))
	mustCreate(t, st, newWorkspace("frontend", "ENG-1"))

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
	w := newWorkspace("backend", "ENG-1")
	w.Archived, w.Adopted, w.Missing = true, true, true
	mustCreate(t, st, w)

	got, err := Resolve(st, "backend/ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != w.Repo || got.RepoName != "backend" || got.WorktreePath != w.WorktreePath ||
		!got.CreatedAt.Equal(w.CreatedAt) || !got.Archived || !got.Adopted || !got.Missing || got.SessionID != w.SessionID {
		t.Errorf("Resolve = %+v, want %+v", got, w)
	}
}

func TestListIsSortedByQualifiedName(t *testing.T) {
	st := testStore(t)
	mustCreate(t, st, newWorkspace("frontend", "b"))
	mustCreate(t, st, newWorkspace("backend", "z"))
	mustCreate(t, st, newWorkspace("backend", "a"))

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

func TestDeleteRemovesTheWorkspaceAndItsSession(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "ENG-1"))

	if err := Delete(st, w); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(st, "backend/ENG-1", ""); err == nil {
		t.Error("workspace still resolves after Delete")
	}
	var n int
	st.DB.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n)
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

func TestSessionName(t *testing.T) {
	w := &Workspace{Name: "my-feature", RepoName: "app"}
	if got := w.SessionName(); got != "app/my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "app/my-feature")
	}
}

func TestSessionNameNoRepo(t *testing.T) {
	w := &Workspace{Name: "my-feature"}
	if got := w.SessionName(); got != "my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "my-feature")
	}
}

func TestArchiveHidesAndResumeBringsBack(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "a"))
	if err := SetArchived(st, w.SessionID, true); err != nil {
		t.Fatal(err)
	}
	got, _ := Resolve(st, "backend/a", "")
	if !got.Archived {
		t.Fatal("not archived")
	}
	SetArchived(st, w.SessionID, false)
	if got, _ := Resolve(st, "backend/a", ""); got.Archived {
		t.Error("still archived after unarchiving")
	}
}

func TestTouchKeepsTheLatestActivity(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "a"))
	t1 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	Touch(st, w.SessionID, t1)
	Touch(st, w.SessionID, t1.Add(-time.Hour)) // an older report changes nothing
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
