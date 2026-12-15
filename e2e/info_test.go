package e2e

import (
	"strings"
	"testing"
)

// subTaskSandbox makes tasks with the names given, each with a backend
// worktree, and sets each child's parent.
func subTaskSandbox(t *testing.T, names []string, parentOf map[string]string) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.Repo("backend")
	for _, name := range names {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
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
	s.T.Helper()
	out, err := s.Wisp(s.Home, "info", name)
	if err != nil {
		s.T.Fatalf("wisp info %s: %v\n%s", name, err, out)
	}
	return out
}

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
