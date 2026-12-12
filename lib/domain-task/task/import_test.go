package task_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
)

// legacyDir writes old-style JSON records into a fresh "worktrees" folder.
func legacyDir(t *testing.T, records map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "worktrees")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range records {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func record(name, repoName, path string) string {
	return `{"name":"` + name + `","repo":"github.com/acme/` + repoName + `","repo_name":"` + repoName +
		`","worktree_path":"` + path + `","created_at":"2026-07-20T19:39:50.09694Z"}`
}

func existsIn(paths ...string) func(string) bool {
	return func(p string) bool {
		for _, x := range paths {
			if x == p {
				return true
			}
		}
		return false
	}
}

// save records each worktree as the import command's save does, without
// its session.
func save(st *sqlite.Store) func(*task.Worktree) error {
	return func(w *task.Worktree) error { return tasktest.AddOldLayout(st, w) }
}

func TestImportCreatesRecordsAndMovesTheFolderAside(t *testing.T) {
	st := testStore(t)
	dir := legacyDir(t, map[string]string{
		"a": record("a", "backend", "/w/backend/a"),
		"b": record("b", "frontend", "/w/frontend/b"),
	})

	rep, err := task.Import(st, dir, existsIn("/w/backend/a", "/w/frontend/b"), save(st), false)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if strings.Join(rep.Imported, ",") != "backend/a,frontend/b" {
		t.Errorf("Imported = %v", rep.Imported)
	}
	if _, err := task.ResolveWorktree(st, "frontend/b", ""); err != nil {
		t.Errorf("frontend/b not imported: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the JSON folder is still at %s", dir)
	}
	if rep.MovedTo != dir+".bak" {
		t.Errorf("MovedTo = %q, want %q", rep.MovedTo, dir+".bak")
	}
	if _, err := os.Stat(filepath.Join(dir+".bak", "a.json")); err != nil {
		t.Errorf("the backup folder lost a.json: %v", err)
	}
}

func TestImportKeepsTheCreationTime(t *testing.T) {
	st := testStore(t)
	dir := legacyDir(t, map[string]string{"a": record("a", "backend", "/w/backend/a")})
	if _, err := task.Import(st, dir, existsIn("/w/backend/a"), save(st), false); err != nil {
		t.Fatal(err)
	}
	w, err := task.ResolveWorktree(st, "backend/a", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := w.CreatedAt.Format("2006-01-02T15:04:05"); got != "2026-07-20T19:39:50" {
		t.Errorf("CreatedAt = %s", got)
	}
}

func TestImportFlagsRecordsWhoseWorktreeIsMissing(t *testing.T) {
	st := testStore(t)
	dir := legacyDir(t, map[string]string{"gone": record("gone", "backend", "/w/backend/gone")})

	rep, err := task.Import(st, dir, existsIn(), save(st), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Missing, ",") != "backend/gone" {
		t.Errorf("Missing = %v", rep.Missing)
	}
	w, err := task.ResolveWorktree(st, "backend/gone", "")
	if err != nil {
		t.Fatal(err)
	}
	if !w.Missing {
		t.Error("the record isn't flagged missing")
	}
}

func TestImportDryRunChangesNothing(t *testing.T) {
	st := testStore(t)
	dir := legacyDir(t, map[string]string{"a": record("a", "backend", "/w/backend/a")})

	rep, err := task.Import(st, dir, existsIn("/w/backend/a"), save(st), true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Imported, ",") != "backend/a" {
		t.Errorf("dry run Imported = %v, want what it would import", rep.Imported)
	}
	if all, _ := task.List(st); len(all) != 0 {
		t.Errorf("dry run wrote %d records", len(all))
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("dry run moved the folder: %v", err)
	}
	if rep.MovedTo != "" {
		t.Errorf("dry run MovedTo = %q", rep.MovedTo)
	}
}

func TestImportSkipsRecordsAlreadyInTheDatabase(t *testing.T) {
	st := testStore(t)
	mustAddOldLayout(t, st, &task.Worktree{Name: "a", Repo: "github.com/acme/backend", RepoName: "backend", Path: "/w/backend/a"})
	dir := legacyDir(t, map[string]string{
		"a": record("a", "backend", "/w/backend/a"),
		"b": record("b", "backend", "/w/backend/b"),
	})

	rep, err := task.Import(st, dir, existsIn("/w/backend/a", "/w/backend/b"), save(st), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Skipped, ",") != "backend/a" || strings.Join(rep.Imported, ",") != "backend/b" {
		t.Errorf("Skipped = %v, Imported = %v", rep.Skipped, rep.Imported)
	}
}

func TestImportDerivesAMissingRepoNameFromThePath(t *testing.T) {
	st := testStore(t)
	dir := legacyDir(t, map[string]string{
		"a": `{"name":"a","repo":"","repo_name":"","worktree_path":"/w/tools/a","created_at":"2026-07-20T19:39:50Z"}`,
	})
	if _, err := task.Import(st, dir, existsIn("/w/tools/a"), save(st), false); err != nil {
		t.Fatal(err)
	}
	if _, err := task.ResolveWorktree(st, "tools/a", ""); err != nil {
		t.Errorf("repo name not derived from the path: %v", err)
	}
}

// On the first run two wisp processes (the picker and a command) may both
// find the JSON folder: one imports it, the other waits and finds it gone,
// and neither fails.
func TestImportRunTwiceAtOnceImportsOnce(t *testing.T) {
	for round := 0; round < 10; round++ {
		path := filepath.Join(t.TempDir(), "wisp.db")
		records := map[string]string{}
		for i := 0; i < 20; i++ {
			name := fmt.Sprintf("w%d", i)
			records[name] = record(name, "backend", "/w/backend/"+name)
		}
		dir := legacyDir(t, records)

		reps := make([]task.ImportReport, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range reps {
			st, err := sqlite.Open(path) // a process of its own
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			wg.Add(1)
			go func() {
				defer wg.Done()
				reps[i], errs[i] = task.Import(st, dir, existsIn(), save(st), false)
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: import %d: %v", round, i, err)
			}
		}
		if n := len(reps[0].Imported) + len(reps[1].Imported); n != 20 {
			t.Fatalf("round %d: imported %d records in all, want 20", round, n)
		}
		if (reps[0].MovedTo == "") == (reps[1].MovedTo == "") {
			t.Fatalf("round %d: moved aside by %q and %q, want by one", round, reps[0].MovedTo, reps[1].MovedTo)
		}
	}
}

func TestImportWithNoFolderDoesNothing(t *testing.T) {
	st := testStore(t)
	rep, err := task.Import(st, filepath.Join(t.TempDir(), "absent"), existsIn(), save(st), false)
	if err != nil {
		t.Fatalf("Import of an absent folder: %v", err)
	}
	if len(rep.Imported)+len(rep.Skipped) != 0 || rep.MovedTo != "" {
		t.Errorf("report = %+v, want empty", rep)
	}
}

func TestAdoptRecordsUnrecordedWorktreesAsArchived(t *testing.T) {
	st := testStore(t)
	root := t.TempDir()
	mk := func(rel string, git bool) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if git {
			if err := os.WriteFile(filepath.Join(p, ".git"), []byte("gitdir: /x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	mk("backend/a", true)
	recorded := mk("backend/b", true)
	mk("backend/empty", false)
	mk("backend/has.dot", true)
	mk("frontend/x", true)
	mustAddOldLayout(t, st, &task.Worktree{Name: "b", Repo: "github.com/acme/backend", RepoName: "backend", Path: recorded})
	isWorktree := func(p string) bool { _, err := os.Stat(filepath.Join(p, ".git")); return err == nil }
	repoOf := func(p string) string { return "github.com/acme/" + filepath.Base(filepath.Dir(p)) }

	rep, err := task.Adopt(st, root, isWorktree, repoOf, save(st), true)
	if err != nil {
		t.Fatal(err)
	}
	if all, _ := task.List(st); len(all) != 1 {
		t.Fatalf("a dry run adopted: %d records", len(all))
	}
	rep, err = task.Adopt(st, root, isWorktree, repoOf, save(st), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Adopted, " ") != "backend/a frontend/x" || strings.Join(rep.BadName, " ") != "backend/has.dot" {
		t.Errorf("report = %+v", rep)
	}
	a, err := task.ResolveWorktree(st, "backend/a", "")
	if err != nil || !a.Archived || !a.Adopted || a.Repo != "github.com/acme/backend" {
		t.Errorf("adopted = %+v, %v", a, err)
	}
	if rep, _ := task.Adopt(st, root, isWorktree, repoOf, save(st), false); len(rep.Adopted) != 0 {
		t.Errorf("adopted twice: %v", rep.Adopted)
	}
}

func TestAdoptSkipsDotFolders(t *testing.T) {
	st := testStore(t)
	root := t.TempDir()
	for _, rel := range []string{".trash/backend-x-20261207-150405", "backend/x"} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, ".git"), []byte("gitdir: /x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	isWorktree := func(p string) bool { _, err := os.Stat(filepath.Join(p, ".git")); return err == nil }
	repoOf := func(p string) string { return "github.com/acme/" + filepath.Base(filepath.Dir(p)) }

	rep, err := task.Adopt(st, root, isWorktree, repoOf, save(st), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Adopted, " ") != "backend/x" || len(rep.BadName) != 0 {
		t.Errorf("report = %+v, want only backend/x", rep)
	}
}
