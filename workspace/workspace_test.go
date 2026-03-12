package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ws-test")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WS_STATE_DIR", dir)
	return dir
}

func TestSaveAndLoad(t *testing.T) {
	testDir(t)
	w := &Workspace{
		Name:         "my-feature",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/worktrees/app/my-feature",
		CreatedAt:    time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC),
	}

	if err := Save(w); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	got, err := Load("my-feature")
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if got.Name != w.Name {
		t.Errorf("Name = %q, want %q", got.Name, w.Name)
	}
	if got.Repo != w.Repo {
		t.Errorf("Repo = %q, want %q", got.Repo, w.Repo)
	}
	if got.RepoName != w.RepoName {
		t.Errorf("RepoName = %q, want %q", got.RepoName, w.RepoName)
	}
	if got.WorktreePath != w.WorktreePath {
		t.Errorf("WorktreePath = %q, want %q", got.WorktreePath, w.WorktreePath)
	}
	if !got.CreatedAt.Equal(w.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, w.CreatedAt)
	}
}

func TestExists(t *testing.T) {
	testDir(t)

	if Exists("nonexistent") {
		t.Error("Exists() = true for nonexistent workspace")
	}

	w := &Workspace{
		Name:         "test-ws",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/test",
		CreatedAt:    time.Now().UTC(),
	}
	if err := Save(w); err != nil {
		t.Fatal(err)
	}

	if !Exists("test-ws") {
		t.Error("Exists() = false for saved workspace")
	}
}

func TestDelete(t *testing.T) {
	testDir(t)

	w := &Workspace{
		Name:         "to-delete",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/test",
		CreatedAt:    time.Now().UTC(),
	}
	if err := Save(w); err != nil {
		t.Fatal(err)
	}

	if err := Delete("to-delete"); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}

	if Exists("to-delete") {
		t.Error("workspace still exists after Delete()")
	}
}

func TestList(t *testing.T) {
	testDir(t)

	for _, name := range []string{"ws-a", "ws-b", "ws-c"} {
		w := &Workspace{
			Name:         name,
			Repo:         "github.com/acme/app",
			RepoName:     "app",
			WorktreePath: "/tmp/" + name,
			CreatedAt:    time.Now().UTC(),
		}
		if err := Save(w); err != nil {
			t.Fatal(err)
		}
	}

	list, err := List()
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}

	if len(list) != 3 {
		t.Errorf("List() len = %d, want 3", len(list))
	}
}

func TestLoadNotFound(t *testing.T) {
	testDir(t)

	_, err := Load("nonexistent")
	if err == nil {
		t.Error("Load() expected error for nonexistent workspace")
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
	w := &Workspace{
		Name:     "my-feature",
		RepoName: "app",
	}
	got := w.SessionName()
	if got != "app/my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "app/my-feature")
	}
}

func TestSessionNameNoRepo(t *testing.T) {
	w := &Workspace{
		Name:     "my-feature",
		RepoName: "",
	}
	got := w.SessionName()
	if got != "my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "my-feature")
	}
}
