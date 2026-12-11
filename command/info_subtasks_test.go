package command

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/domain-task/task"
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

// info names a task's parent and its direct sub tasks, and nothing for a
// task with neither.
func TestInfoListsParentAndSubTasks(t *testing.T) {
	s := subTaskSandbox(t, []string{"P", "C", "E", "D", "U"}, map[string]string{"C": "P", "E": "P", "D": "C"})
	if out := s.info("C"); !reflect.DeepEqual(rowsKeyed(out, "parent"), []string{"P"}) ||
		!reflect.DeepEqual(rowsKeyed(out, "sub task"), []string{"D"}) {
		t.Errorf("wisp info C:\n%s\nwant one parent row, P, and one sub task row, D", out)
	}
	out := s.info("P")
	if got := rowsKeyed(out, "sub task"); !reflect.DeepEqual(got, []string{"C", "E"}) {
		t.Errorf("wisp info P's sub tasks = %q, want C then E, and not D:\n%s", got, out)
	}
	if got := rowsKeyed(out, "parent"); got != nil {
		t.Errorf("wisp info P has parent rows %q:\n%s", got, out)
	}
}

// A task with no parent and no sub tasks shows the rows it always did.
func TestInfoOfAPlainTaskHasNoParentOrSubTaskRows(t *testing.T) {
	s := subTaskSandbox(t, []string{"U"}, nil)
	out := s.info("U")
	want := []string{"task", "folder", "number", "session", "windows", "repo", "path", "branch", "created", "setup"}
	if got := infoKeys(out); !reflect.DeepEqual(got, want) {
		t.Errorf("wisp info U rows = %q, want %q:\n%s", got, want, out)
	}
}

// Removing a parent clears its sub task's link, so info shows no parent
// row for it, and says nothing went wrong.
func TestInfoOfASubTaskWhoseParentWasRemoved(t *testing.T) {
	s := subTaskSandbox(t, []string{"P", "C"}, map[string]string{"C": "P"})
	if out, err := s.wisp(s.home, "remove", "--force", "P"); err != nil {
		t.Fatalf("wisp remove P: %v\n%s", err, out)
	}
	out := s.info("C")
	if got := rowsKeyed(out, "parent"); got != nil || strings.Contains(out, "wisp:") {
		t.Errorf("wisp info C after removing P:\n%s\nwant no parent row and no warning", out)
	}
	if !hasRow(out, "task", "C") {
		t.Errorf("wisp info C:\n%s\nwant its task row", out)
	}
}

// An archived parent or sub task is still a task: info names it.
func TestInfoNamesAnArchivedParentAndSubTask(t *testing.T) {
	s := subTaskSandbox(t, []string{"P", "C"}, map[string]string{"C": "P"})
	if out, err := s.wisp(s.home, "archive", "P"); err != nil {
		t.Fatalf("wisp archive P: %v\n%s", err, out)
	}
	if out := s.info("C"); !hasRow(out, "parent", "P") {
		t.Errorf("wisp info C with P archived:\n%s\nwant a parent P row", out)
	}
	if out := s.info("P"); !hasRow(out, "sub task", "C") || !hasRow(out, "state", "archived") {
		t.Errorf("wisp info P, archived:\n%s\nwant a sub task C row and state archived", out)
	}
	if out, err := s.wisp(s.home, "archive", "C"); err != nil {
		t.Fatalf("wisp archive C: %v\n%s", err, out)
	}
	if out := s.info("P"); !hasRow(out, "sub task", "C") {
		t.Errorf("wisp info P with C archived:\n%s\nwant a sub task C row", out)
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

// A read that fails is reported on stderr, and info goes on without the
// rows.
func TestParentAndSubTaskRowsReportAFailedRead(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "P")
	st.Close()
	var rows []string
	stderr := stderrOf(t, func() {
		parentAndSubTaskRows(st, &task.Task{ID: w.TaskID, Name: "P", ParentID: w.TaskID}, func(k, v string) { rows = append(rows, k+" "+v) })
	})
	if !strings.HasPrefix(stderr, "wisp: reading sub tasks: ") || rows != nil {
		t.Errorf("stderr %q, rows %q; want wisp: reading sub tasks: and no rows", stderr, rows)
	}
}
