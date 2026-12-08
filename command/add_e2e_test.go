package command

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// listAll is `wisp list --all --json`: every task.
func (s *sandbox) listAll() []listTask {
	s.t.Helper()
	out, err := s.wisp(s.home, "list", "--all", "--json")
	if err != nil {
		s.t.Fatalf("wisp list: %v\n%s", err, out)
	}
	var tasks []listTask
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		s.t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	return tasks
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
	for _, tk := range s.listAll() {
		if tk.Archived {
			t.Errorf("%s is still archived, though it runs", tk.Name)
		}
	}
}

// A folder already at the new worktree's path (a leftover, or a worktree
// made by hand) is never recorded as the new worktree.
func TestAddRefusesAFolderAlreadyAtTheWorktreePath(t *testing.T) {
	s := newSandbox(t, "")
	src := s.repo("backend")
	wt := s.path("worktrees/feat/backend")
	s.run(src, "git", "worktree", "add", "-q", "-b", "by-hand", wt)

	out, err := s.wisp(src, "add", "feat", "--no-attach")
	if err == nil || !strings.Contains(out, "exists") {
		t.Errorf("wisp add feat: err = %v, want a refusal saying the folder exists\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Error("the folder already there was recorded as feat's backend")
	}
	if s.hasSession("feat") {
		t.Error("a session was opened on it")
	}
}

// localRepo makes src/<name>, a repo with one commit and no origin.
func (s *sandbox) localRepo(name string) string {
	s.t.Helper()
	dir := s.path("src/" + name)
	s.run(s.home, "git", "init", "-q", "-b", "main", dir)
	s.run(dir, "git", "commit", "-q", "--allow-empty", "-m", "first")
	return dir
}

// Repos with no origin are told apart by their folder, as the import does,
// so one task can hold a worktree of each.
func TestAddInTwoReposWithNoOriginKeepsThemApart(t *testing.T) {
	s := newSandbox(t, "")
	foo, bar := s.localRepo("foo"), s.localRepo("bar")
	if out, err := s.wisp(foo, "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X in foo: %v\n%s", err, out)
	}
	if out, err := s.wisp(bar, "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X in bar: %v\n%s", err, out)
	}
	for _, repo := range []string{"foo", "bar"} {
		if !s.hasRecord(s.path("worktrees/X/" + repo)) {
			t.Errorf("no record for X's %s", repo)
		}
	}
}

// When the record can't be saved (here, a second clone of the same origin
// joins a task that already has a worktree of that origin), add makes no
// worktree or branch.
func TestAnAddThatCantBeRecordedLeavesNoWorktree(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	other := s.path("src/backend-copy")
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), other)
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X: %v\n%s", err, out)
	}

	out, err := s.wisp(other, "add", "X", "--no-attach")
	if err == nil {
		t.Fatalf("wisp add X in a second clone of the same origin succeeded\n%s", out)
	}
	if exists(s.path("worktrees/X/backend-copy")) {
		t.Error("a worktree was left behind with no record")
	}
	if b := s.run(other, "git", "branch", "--list", "X"); b != "" {
		t.Errorf("branch X was left behind: %q", b)
	}
}

// A repo folder named with a dot (next.js) gives windows like
// next.js:terminal, which tmux would read as window js:terminal of session
// next if they were addressed by name. Removing the repo closes its
// windows and leaves the others; removing the task stops its session.
func TestRemoveClosesTheWindowsOfARepoWithADotInItsName(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("next.js")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/next.js"), "add", "feat", "--repos", "next.js,backend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if _, ok := s.windowsOf("feat")["next.js:terminal"]; !ok {
		t.Fatalf("no window next.js:terminal in feat after add: %v", s.windowsOf("feat"))
	}
	if out, err := s.wisp(s.home, "remove", "--force", "feat/next.js"); err != nil {
		t.Fatalf("wisp remove feat/next.js: %v\n%s", err, out)
	}
	windows := s.windowsOf("feat")
	if _, ok := windows["next.js:terminal"]; ok {
		t.Errorf("next.js:terminal is still open: %v", windows)
	}
	if _, ok := windows["backend:terminal"]; !ok {
		t.Errorf("backend:terminal closed too: %v", windows)
	}
	if out, err := s.wisp(s.home, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove feat: %v\n%s", err, out)
	}
	if s.hasSession("feat") {
		t.Error("remove left the session running")
	}
}

// agentAndShell is a config with an agent window (sleep stands in for one)
// and a shell window.
const agentAndShell = "[restore]\nallow = [\"sleep\"]\n" +
	"[[windows]]\nname = \"agent\"\ncommand = \"sleep 600\"\n" +
	"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"

// windowsOf maps a session's window names to their pane's folder.
func (s *sandbox) windowsOf(session string) map[string]string {
	s.t.Helper()
	out := s.tmux("list-panes", "-s", "-t", "="+session+":", "-F", "#{window_name}\t#{pane_current_path}")
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if name, dir, ok := strings.Cut(line, "\t"); ok {
			got[name] = dir
		}
	}
	return got
}

func TestAddFromARepoMakesATaskWithOneWorktree(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("backend")

	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	wt := s.path("worktrees/feat/backend")
	if !s.hasRecord(wt) {
		t.Fatalf("no record at %s: %v", wt, s.listAll())
	}
	if b := s.run(wt, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if !s.hasSession("feat") {
		t.Fatal("no session feat")
	}
	want := map[string]string{"agent": s.path("worktrees/feat"), "backend:terminal": wt}
	if got := s.windowsOf("feat"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("windows %v, want %v", got, want)
	}
}

func TestAddFromAnotherRepoJoinsTheTask(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add in backend: %v\n%s", err, out)
	}

	if out, err := s.wisp(s.path("src/frontend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add in frontend: %v\n%s", err, out)
	}

	front := s.path("worktrees/feat/frontend")
	if !s.hasRecord(front) {
		t.Fatalf("no record at %s: %v", front, s.listAll())
	}
	if b := s.run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the frontend worktree is on %q, want feat", b)
	}
	want := map[string]string{
		"agent":             s.path("worktrees/feat"),
		"backend:terminal":  s.path("worktrees/feat/backend"),
		"frontend:terminal": front,
	}
	if got := s.windowsOf("feat"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("windows %v, want %v", got, want)
	}
}
