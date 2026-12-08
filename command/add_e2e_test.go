package command

import (
	"encoding/json"
	"testing"
)

// listAll is `wisp list --all --json`, by worktree path.
func (s *sandbox) listAll() map[string]listEntry {
	s.t.Helper()
	out, err := s.wisp(s.home, "list", "--all", "--json")
	if err != nil {
		s.t.Fatalf("wisp list: %v\n%s", err, out)
	}
	var entries []listEntry
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		s.t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	byPath := map[string]listEntry{}
	for _, e := range entries {
		byPath[e.Path] = e
	}
	return byPath
}

// Archiving applies to a whole task, so bringing one back by adding a repo
// to it brings all of it back.
func TestAddingARepoToAnArchivedTaskUnarchivesIt(t *testing.T) {
	s := taskSandbox(t, "")
	s.repo("tools")
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	if out, err := s.wisp(s.path("src/tools"), "add", "ENG-1", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if !s.hasSession("ENG-1") {
		t.Fatal("the task's session isn't running")
	}
	for path, e := range s.listAll() {
		if e.Archived {
			t.Errorf("%s is still archived, though its task runs", path)
		}
	}
}

// A repo folder named with a dot (next.js) gives sessions like
// next.js/feat, which tmux would read as window js/feat of session next.
func TestRemoveStopsTheSessionOfARepoWithADotInItsName(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("next.js")
	if out, err := s.wisp(s.path("src/next.js"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if !s.hasSession("next.js/feat") {
		t.Fatal("no session next.js/feat after add")
	}
	if out, err := s.wisp(s.home, "remove", "--force", "next.js/feat"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	if s.hasSession("next.js/feat") {
		t.Error("remove left the session running")
	}
}
