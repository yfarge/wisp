package command

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/gateway/sqlite"
)

// infoKeys is each row's key in wisp info's output, in order: the first
// ten columns, trimmed. Blank lines are left out.
func infoKeys(out string) []string {
	var keys []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		keys = append(keys, strings.TrimSpace(line[:min(10, len(line))]))
	}
	return keys
}

// hasRow reports whether info's output has a row with key k and value v.
func hasRow(out, k, v string) bool {
	for _, line := range strings.Split(out, "\n") {
		if len(line) > 11 && strings.TrimSpace(line[:10]) == k && line[11:] == v {
			return true
		}
	}
	return false
}

// rowsKeyed is every value of info's rows with key k, in order.
func rowsKeyed(out, k string) []string {
	var vals []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) > 11 && strings.TrimSpace(line[:10]) == k {
			vals = append(vals, line[11:])
		}
	}
	return vals
}

// subTaskSandbox makes tasks with the names given, each with a backend
// worktree, and sets each child's parent.
func subTaskSandbox(t *testing.T, names []string, parentOf map[string]string) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range names {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	st := s.store()
	defer st.Close()
	for child, parent := range parentOf {
		if _, err := st.DB.Exec(`UPDATE task SET parent_id = (SELECT id FROM task WHERE name = ?) WHERE name = ?`, parent, child); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s *sandbox) info(name string) string {
	s.t.Helper()
	out, err := s.wisp(s.home, "info", name)
	if err != nil {
		s.t.Fatalf("wisp info %s: %v\n%s", name, err, out)
	}
	return out
}

// infoOf is what printInfo writes for it, the whole task.
func infoOf(it view.Item) string {
	var b strings.Builder
	printInfo(&b, it, "")
	return b.String()
}

// info names a task's parent and its direct sub tasks, and nothing for a
// task with neither.
//
// This and the next three tests render built Items. Assemble's
// TestSubTasksAreDirectAndNamed works out Parent and SubTasks; the golden
// file's info P and info Q, and TestInfoShowsTheMarkBeforeParentAndSubTasks,
// run them end to end.
func TestInfoListsParentAndSubTasks(t *testing.T) {
	out := infoOf(view.Item{Name: "C", ParentID: "p1", Parent: "P", SubTasks: []string{"D"}})
	if !reflect.DeepEqual(rowsKeyed(out, "parent"), []string{"P"}) || !reflect.DeepEqual(rowsKeyed(out, "sub task"), []string{"D"}) {
		t.Errorf("wisp info C:\n%s\nwant one parent row, P, and one sub task row, D", out)
	}
	out = infoOf(view.Item{Name: "P", SubTasks: []string{"C", "E"}})
	if got := rowsKeyed(out, "sub task"); !reflect.DeepEqual(got, []string{"C", "E"}) {
		t.Errorf("wisp info P's sub tasks = %q, want C then E:\n%s", got, out)
	}
	if got := rowsKeyed(out, "parent"); got != nil {
		t.Errorf("wisp info P has parent rows %q:\n%s", got, out)
	}
}

// A task with no parent and no sub tasks shows the rows it always did.
// The golden file's info S runs such a task end to end.
func TestInfoOfAPlainTaskHasNoParentOrSubTaskRows(t *testing.T) {
	out := infoOf(view.Item{
		Name: "U", Session: "U", Folder: "/w/U", SubTasks: []string{}, Live: true,
		Windows: []view.WindowRow{{Index: 0, Name: "backend:terminal"}},
		Repos:   []view.RepoRow{{Repo: "backend", Path: "/w/U/backend", Branch: "U", Setup: view.SetupRow{State: "not run"}}},
	})
	want := []string{"task", "folder", "number", "session", "windows", "repo", "path", "branch", "created", "setup"}
	if got := infoKeys(out); !reflect.DeepEqual(got, want) {
		t.Errorf("wisp info U rows = %q, want %q:\n%s", got, want, out)
	}
}

// A sub task whose parent was removed keeps no parent: Assemble gives its
// parent's name as "", and info shows no parent row. Removing the parent
// clears the link (TestRemovingAParentLeavesItsSubTasks), and Assemble
// ignores a parent id that names no task (TestSubTasksAreDirectAndNamed).
func TestInfoOfASubTaskWhoseParentWasRemoved(t *testing.T) {
	out := infoOf(view.Item{Name: "C", ParentID: "gone"})
	if got := rowsKeyed(out, "parent"); got != nil || strings.Contains(out, "wisp:") {
		t.Errorf("wisp info C after removing P:\n%s\nwant no parent row and no warning", out)
	}
	if !hasRow(out, "task", "C") {
		t.Errorf("wisp info C:\n%s\nwant its task row", out)
	}
}

// An archived parent or sub task is still a task: info names it.
// TestInfoShowsTheMarkBeforeParentAndSubTasks archives a sub task end to
// end.
func TestInfoNamesAnArchivedParentAndSubTask(t *testing.T) {
	if out := infoOf(view.Item{Name: "C", ParentID: "p1", Parent: "P"}); !hasRow(out, "parent", "P") {
		t.Errorf("wisp info C with P archived:\n%s\nwant a parent P row", out)
	}
	if out := infoOf(view.Item{Name: "P", Archived: true, SubTasks: []string{"C"}}); !hasRow(out, "sub task", "C") || !hasRow(out, "state", "archived") {
		t.Errorf("wisp info P, archived:\n%s\nwant a sub task C row and state archived", out)
	}
}

// stderrOf runs f and gives what it wrote to stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	old := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = old }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A database that fails part-way fails info, and info prints nothing
// before the error (Decision 14). Resolving the task doesn't read port_block, so
// the task is found first.
func TestInfoFailsWhenTheDatabaseFails(t *testing.T) {
	isolatedState(t)
	st, err := sqlite.OpenCurrent(sqlite.DefaultPath()) // isolatedState's wispd made it
	if err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "a")
	if _, err := st.DB.Exec("DROP TABLE port_block"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var runErr error
	var out string
	stderr := stderrOf(t, func() { out = stdoutOf(t, func() { runErr = RunInfo([]string{"a"}) }) })
	const prefix = "reading a: reading task numbers: "
	if runErr == nil || errs.CodeOf(runErr) != errs.Internal || !strings.HasPrefix(runErr.Error(), prefix) {
		t.Errorf("RunInfo = %v, want an internal error starting %q", runErr, prefix)
	}
	if out != "" || stderr != "" {
		t.Errorf("RunInfo printed %q on stdout and %q on stderr, want nothing", out, stderr)
	}
}
