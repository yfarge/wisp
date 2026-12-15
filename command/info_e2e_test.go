package command

import (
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
