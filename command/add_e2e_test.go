package command

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"wisp/lib/gateway/sqlite"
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
	// Archived is kept per worktree: each record is checked, since the
	// task reads archived only when all of them are.
	got := s.archivedByRepo("ENG-1")
	if len(got) != 3 {
		t.Fatalf("ENG-1's worktrees: %v, want backend, frontend and tools", got)
	}
	for repo, archived := range got {
		if archived {
			t.Errorf("%s's worktree is still archived, though its task runs", repo)
		}
	}
}

// archivedByRepo reads each worktree record of a task: repo → archived.
func (s *sandbox) archivedByRepo(taskName string) map[string]bool {
	s.t.Helper()
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT w.repo_name, w.archived FROM worktree w
		JOIN task_member m ON m.worktree_id = w.id
		WHERE m.task_id = (SELECT id FROM task WHERE name = ?)`, taskName)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var repo string
		var archived bool
		if err := rows.Scan(&repo, &archived); err != nil {
			s.t.Fatal(err)
		}
		out[repo] = archived
	}
	return out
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

func TestAddReposFromTheTaskFolderAddsToThatTask(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if out, err := s.wisp(s.path("worktrees/feat"), "add", "--repos", "frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add --repos in the task folder: %v\n%s", err, out)
	}

	front := s.path("worktrees/feat/frontend")
	if !s.hasRecord(front) {
		t.Fatalf("no record at %s: %v", front, s.listAll())
	}
	if b := s.run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the frontend worktree is on %q, want feat", b)
	}
	if got := s.windowsOf("feat"); got["frontend:terminal"] != front {
		t.Errorf("windows %v, want frontend:terminal at %s", got, front)
	}
}

func TestAddReposWithNoTaskOutsideATaskStillNeedsAName(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("frontend")
	out, err := s.wisp(s.home, "add", "--repos", "frontend", "--no-attach")
	if err == nil || !strings.Contains(out, "usage: wisp add") {
		t.Errorf("want the usage error, got %v\n%s", err, out)
	}
}

// Two adds of one repo to one task race: the record is saved before git
// is touched, and (repo, name) is unique, so the loser stops before
// making a worktree, branch or folder, and leaves the winner's record.
func TestTwoAddsToOneTaskLeaveOneWorktreeEach(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	type result struct {
		out string
		err error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := s.wisp(s.path("worktrees/feat"), "add", "--repos", "frontend", "--no-attach")
			results[i] = result{out, err}
		}()
	}
	wg.Wait()

	// Whichever got there second either found it in the task or lost the
	// insert; both say so. At least one must have succeeded.
	ok := 0
	for _, r := range results {
		if r.err == nil {
			ok++
			continue
		}
		if !strings.Contains(r.out, "already") {
			t.Errorf("the losing add failed for another reason: %v\n%s", r.err, r.out)
		}
	}
	if ok == 0 {
		t.Fatalf("no add succeeded: %+v", results)
	}

	front := s.path("worktrees/feat/frontend")
	if !s.hasRecord(front) {
		t.Fatalf("the winner's record is gone: %v", s.listAll())
	}
	count := 0
	for _, task := range s.listAll() {
		for _, r := range task.Repos {
			if r.Path == front {
				count++
			}
		}
	}
	if count != 1 {
		t.Errorf("%d records at %s, want 1", count, front)
	}
	if b := s.run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if wts := s.run(s.path("src/frontend"), "git", "worktree", "list", "--porcelain"); strings.Count(wts, "worktree ") != 2 {
		t.Errorf("want the main checkout and one worktree:\n%s", wts)
	}
	entries, _ := os.ReadDir(s.path("worktrees/feat"))
	var names []string
	for _, e := range entries {
		if e.Name() != ".claude" { // the task's settings
			names = append(names, e.Name())
		}
	}
	if fmt.Sprint(names) != "[backend frontend]" {
		t.Errorf("task folder holds %v", names)
	}
}

// A worktree that can't be made (here, from a base ref that doesn't exist)
// takes its record back with it, and the task folder it made. A regression
// pin: it passes before and after add returns its errors.
func TestAFailedWorktreeLeavesNoRecord(t *testing.T) {
	s := newSandbox(t, "")
	src := s.repo("backend")

	_, stderr, code := s.wispSplit("add from a missing base ref", src, nil, "", "add", "X", "nosuchref", "--no-attach")
	if code != 1 {
		t.Errorf("exit code %d, want 1\n%s", code, stderr)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "wisp: creating the backend worktree: ") {
		t.Errorf("last line %q, want it to start wisp: creating the backend worktree: ", last)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree"} {
		var n int
		if err := st.DB.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE name = 'X'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d %s rows for X, want none", n, table)
		}
	}
	if exists(s.path("worktrees/X")) {
		t.Error("the task folder was left behind")
	}
}
