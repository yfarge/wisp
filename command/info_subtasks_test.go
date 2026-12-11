package command

import (
	"strings"
	"testing"
)

// info names a task's parent and its direct sub tasks, and nothing for a
// task with neither.
func TestInfoListsParentAndSubTasks(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range []string{"P", "C", "E", "D", "U"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add %s: %v\n%s", name, err, out)
		}
	}
	st := s.store()
	for child, parent := range map[string]string{"C": "P", "E": "P", "D": "C"} {
		if _, err := st.DB.Exec(`UPDATE task SET parent_id = (SELECT id FROM task WHERE name = ?) WHERE name = ?`, parent, child); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	info := func(name string) string {
		out, err := s.wisp(s.home, "info", name)
		if err != nil {
			t.Fatalf("wisp info %s: %v\n%s", name, err, out)
		}
		return out
	}
	if out := info("C"); !strings.Contains(out, "parent     P\n") || !strings.Contains(out, "sub task   D\n") {
		t.Errorf("wisp info C:\n%s\nwant a parent P row and a sub task D row", out)
	}
	out := info("P")
	if !strings.Contains(out, "sub task   C\nsub task   E\n") || strings.Contains(out, "sub task   D") {
		t.Errorf("wisp info P:\n%s\nwant sub task rows C then E, and none for D", out)
	}
	if strings.Contains(out, "parent ") {
		t.Errorf("wisp info P has a parent row:\n%s", out)
	}
}

// A task with no parent and no sub tasks shows the rows it always did.
func TestInfoOfAPlainTaskHasNoParentOrSubTaskRows(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "U", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	out, err := s.wisp(s.home, "info", "U")
	if err != nil {
		t.Fatalf("wisp info U: %v\n%s", err, out)
	}
	var keys []string
	for _, line := range strings.Split(out, "\n") {
		if line != "" {
			keys = append(keys, strings.Fields(line)[0])
		}
	}
	want := "task folder number session windows repo path branch created setup"
	if got := strings.Join(keys, " "); !strings.HasPrefix(got, want) {
		t.Errorf("wisp info U rows: %s\nwant them to start: %s", got, want)
	}
	if strings.Contains(out, "parent ") || strings.Contains(out, "sub task") {
		t.Errorf("wisp info U:\n%s", out)
	}
}
