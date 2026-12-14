package command

import (
	"os"
	"testing"
)

// wispd imports the old JSON records as it starts (7b-5 F25), so a first
// command finds them in the database, and wisp import, which asks wispd
// and opens no store, has nothing left to import.
func TestTheOldRecordsAreImportedAsWispdStarts(t *testing.T) {
	s := newSandbox(t, "")
	records := s.path(".config/wisp/workspaces")
	s.write(".config/wisp/workspaces/a.json", `{"name":"a","repo":"github.com/acme/backend","repo_name":"backend","worktree_path":"`+
		s.path("old/backend/a")+`","created_at":"2026-07-20T19:39:50Z"}`)

	out, err := s.wisp(s.home, "import", "--dry-run")
	if want := "wisp: no JSON records in " + records + "; nothing to import"; err != nil || out != want {
		t.Errorf("wisp import --dry-run: %v\n%s\nwant %q", err, out, want)
	}
	if _, err := os.Stat(records + ".bak"); err != nil {
		t.Errorf("wispd didn't move the records aside: %v", err)
	}
	if got := s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT name FROM task"); got != "backend/a" {
		t.Errorf("tasks = %q, want backend/a", got)
	}
}
