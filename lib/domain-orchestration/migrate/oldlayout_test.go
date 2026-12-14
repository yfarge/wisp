package migrate

import (
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// Each record brought in from the old layout is its own task with its own
// session, named repo/name. An adopted worktree is archived, so its session
// is stopped; an imported one's isn't.
func TestImportGivesEachOldRecordASessionStoppedWhenArchived(t *testing.T) {
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	legacy := filepath.Join(root, "records")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	imported := filepath.Join(root, "old", "backend", "a")
	record := `{"name":"a","repo":"github.com/acme/backend","repo_name":"backend","worktree_path":"` + imported + `","created_at":"2026-07-20T19:39:50Z"}`
	if err := os.WriteFile(filepath.Join(legacy, "a.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	adopted := filepath.Join(root, "old", "backend", "b")
	for _, dir := range []string{imported, adopted} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := task.Import(st, legacy, func(string) bool { return true }, SaveOldLayout(st), false); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Adopt(st, filepath.Join(root, "old"), func(string) bool { return true },
		func(string) string { return "github.com/acme/backend" }, SaveOldLayout(st), false); err != nil {
		t.Fatal(err)
	}

	for name, archived := range map[string]bool{"backend/a": false, "backend/b": true} {
		w, err := task.ResolveWorktree(st, name, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s, err := session.Get(st, w.TaskID.Qid())
		if err != nil || s.ID != w.TaskID.Qid() || s.Name != name || s.Stopped != archived || w.Archived != archived {
			t.Errorf("%s (archived %v): session = %+v (%v), want %s, stopped %v", name, w.Archived, s, err, name, archived)
		}
	}
}

func TestSaveOldLayoutRefusesARecordedWorktree(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	save := SaveOldLayout(st)
	if err := save(&task.Worktree{Name: "x", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/old/backend/x"}); err != nil {
		t.Fatal(err)
	}
	err = save(&task.Worktree{Name: "x", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/old/backend/x"})
	if err == nil || err.Error() != "worktree 'backend/x' already exists" {
		t.Errorf("a second save of backend/x = %v, want worktree 'backend/x' already exists", err)
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM task").Scan(&n); err != nil || n != 1 {
		t.Errorf("%d tasks (%v), want 1", n, err)
	}
}
