package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// listedTask is a task as wisp list --json prints it.
type listedTask struct {
	Name     string       `json:"name"`
	Folder   string       `json:"folder"`
	About    string       `json:"about"`
	Repos    []listedRepo `json:"repos"`
	Archived bool         `json:"archived"`
	Live     bool         `json:"live"`
	Dormant  bool         `json:"dormant"`
}

// listedRepo is one repo's worktree in a listedTask.
type listedRepo struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Missing bool   `json:"missing"`
}

// listAll is `wisp list --all --json`: every task.
func (s *sandbox) listAll() []listedTask {
	s.T.Helper()
	out, err := s.Wisp(s.Home, "list", "--all", "--json")
	if err != nil {
		s.T.Fatalf("wisp list: %v\n%s", err, out)
	}
	var tasks []listedTask
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		s.T.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	return tasks
}

// Archiving applies to a whole task, so bringing one back by adding a repo
// to it brings all of it back.
func TestAddingARepoToAnArchivedTaskUnarchivesIt(t *testing.T) {
	s := taskSandbox(t, "")
	s.Repo("tools")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	if out, err := s.Wisp(s.Path("src/tools"), "add", "cache-tab", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if !s.HasSession("cache-tab") {
		t.Fatal("the task's session isn't running")
	}
	// Archived is kept per worktree: each record is checked, since the
	// task reads archived only when all of them are.
	got := s.archivedByRepo("cache-tab")
	if len(got) != 3 {
		t.Fatalf("cache-tab's worktrees: %v, want backend, frontend and tools", got)
	}
	for repo, archived := range got {
		if archived {
			t.Errorf("%s's worktree is still archived, though its task runs", repo)
		}
	}
}

// archivedByRepo reads each worktree record of a task: repo → archived.
func (s *sandbox) archivedByRepo(taskName string) map[string]bool {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT w.repo_name, w.archived FROM worktree w
		JOIN task_member m ON m.worktree_id = w.id
		WHERE m.task_id = (SELECT id FROM task WHERE name = ?)`, taskName)
	if err != nil {
		s.T.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var repo string
		var archived bool
		if err := rows.Scan(&repo, &archived); err != nil {
			s.T.Fatal(err)
		}
		out[repo] = archived
	}
	return out
}

// A folder already at the new worktree's path (a leftover, or a worktree
// made by hand) is never recorded as the new worktree.
func TestAddRefusesAFolderAlreadyAtTheWorktreePath(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	wt := s.Path("worktrees/feat/backend")
	s.Run(src, "git", "worktree", "add", "-q", "-b", "by-hand", wt)

	out, err := s.Wisp(src, "add", "feat", "--no-attach")
	if err == nil || !strings.Contains(out, "exists") {
		t.Errorf("wisp add feat: err = %v, want a refusal saying the folder exists\n%s", err, out)
	}
	if s.HasRecord(wt) {
		t.Error("the folder already there was recorded as feat's backend")
	}
	if s.HasSession("feat") {
		t.Error("a session was opened on it")
	}
}

// localRepo makes src/<name>, a repo with one commit and no origin.
func (s *sandbox) localRepo(name string) string {
	s.T.Helper()
	dir := s.Path("src/" + name)
	s.Run(s.Home, "git", "init", "-q", "-b", "main", dir)
	s.Run(dir, "git", "commit", "-q", "--allow-empty", "-m", "first")
	return dir
}

// Repos with no origin are told apart by their folder, as the import does,
// so one task can hold a worktree of each.
func TestAddInTwoReposWithNoOriginKeepsThemApart(t *testing.T) {
	s := newSandbox(t, "")
	foo, bar := s.localRepo("foo"), s.localRepo("bar")
	if out, err := s.Wisp(foo, "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X in foo: %v\n%s", err, out)
	}
	if out, err := s.Wisp(bar, "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X in bar: %v\n%s", err, out)
	}
	for _, repo := range []string{"foo", "bar"} {
		if !s.HasRecord(s.Path("worktrees/X/" + repo)) {
			t.Errorf("no record for X's %s", repo)
		}
	}
}

// When the record can't be saved (here, a second clone of the same origin
// joins a task that already has a worktree of that origin), add makes no
// worktree or branch.
func TestAnAddThatCantBeRecordedLeavesNoWorktree(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	other := s.Path("src/backend-copy")
	s.Run(s.Home, "git", "clone", "-q", s.Path("origin/backend.git"), other)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add X: %v\n%s", err, out)
	}

	out, err := s.Wisp(other, "add", "X", "--no-attach")
	if err == nil {
		t.Fatalf("wisp add X in a second clone of the same origin succeeded\n%s", out)
	}
	if testkit.Exists(s.Path("worktrees/X/backend-copy")) {
		t.Error("a worktree was left behind with no record")
	}
	if b := s.Run(other, "git", "branch", "--list", "X"); b != "" {
		t.Errorf("branch X was left behind: %q", b)
	}
}

// A repo folder named with a dot (next.js) gives windows like
// next.js:terminal, which tmux would read as window js:terminal of session
// next if they were addressed by name. Removing the repo closes its
// windows and leaves the others; removing the task stops its session.
func TestRemoveClosesTheWindowsOfARepoWithADotInItsName(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("next.js")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/next.js"), "add", "feat", "--repos", "next.js,backend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if _, ok := s.windowsOf("feat")["next.js:terminal"]; !ok {
		t.Fatalf("no window next.js:terminal in feat after add: %v", s.windowsOf("feat"))
	}
	if out, err := s.Wisp(s.Home, "remove", "--force", "feat/next.js"); err != nil {
		t.Fatalf("wisp remove feat/next.js: %v\n%s", err, out)
	}
	windows := s.windowsOf("feat")
	if _, ok := windows["next.js:terminal"]; ok {
		t.Errorf("next.js:terminal is still open: %v", windows)
	}
	if _, ok := windows["backend:terminal"]; !ok {
		t.Errorf("backend:terminal closed too: %v", windows)
	}
	if out, err := s.Wisp(s.Home, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove feat: %v\n%s", err, out)
	}
	if s.HasSession("feat") {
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
	s.T.Helper()
	out := s.Tmux("list-panes", "-s", "-t", "="+session+":", "-F", "#{window_name}\t#{pane_current_path}")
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
	s.Repo("backend")

	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	wt := s.Path("worktrees/feat/backend")
	if !s.HasRecord(wt) {
		t.Fatalf("no record at %s: %v", wt, s.listAll())
	}
	if b := s.Run(wt, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if !s.HasSession("feat") {
		t.Fatal("no session feat")
	}
	want := map[string]string{"agent": s.Path("worktrees/feat"), "backend:terminal": wt}
	if got := s.windowsOf("feat"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("windows %v, want %v", got, want)
	}
}

func TestAddFromAnotherRepoJoinsTheTask(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add in backend: %v\n%s", err, out)
	}

	if out, err := s.Wisp(s.Path("src/frontend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add in frontend: %v\n%s", err, out)
	}

	front := s.Path("worktrees/feat/frontend")
	if !s.HasRecord(front) {
		t.Fatalf("no record at %s: %v", front, s.listAll())
	}
	if b := s.Run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the frontend worktree is on %q, want feat", b)
	}
	want := map[string]string{
		"agent":             s.Path("worktrees/feat"),
		"backend:terminal":  s.Path("worktrees/feat/backend"),
		"frontend:terminal": front,
	}
	if got := s.windowsOf("feat"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("windows %v, want %v", got, want)
	}
}

func TestAddReposFromTheTaskFolderAddsToThatTask(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if out, err := s.Wisp(s.Path("worktrees/feat"), "add", "--repos", "frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add --repos in the task folder: %v\n%s", err, out)
	}

	front := s.Path("worktrees/feat/frontend")
	if !s.HasRecord(front) {
		t.Fatalf("no record at %s: %v", front, s.listAll())
	}
	if b := s.Run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the frontend worktree is on %q, want feat", b)
	}
	if got := s.windowsOf("feat"); got["frontend:terminal"] != front {
		t.Errorf("windows %v, want frontend:terminal at %s", got, front)
	}
}

func TestAddReposWithNoTaskOutsideATaskStillNeedsAName(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.Repo("frontend")
	out, err := s.Wisp(s.Home, "add", "--repos", "frontend", "--no-attach")
	if err == nil || !strings.Contains(out, "usage: wisp add") {
		t.Errorf("want the usage error, got %v\n%s", err, out)
	}
}

// Two adds of one repo to one task race: the record is saved before git
// is touched, and (repo, name) is unique, so the loser stops before
// making a worktree, branch or folder, and leaves the winner's record.
func TestTwoAddsToOneTaskLeaveOneWorktreeEach(t *testing.T) {
	s := newSandbox(t, agentAndShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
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
			out, err := s.Wisp(s.Path("worktrees/feat"), "add", "--repos", "frontend", "--no-attach")
			results[i] = result{out, err}
		}()
	}
	wg.Wait()

	// Whichever got there second either found it in the task, found the
	// task busy with the other's run, or lost the insert; each says so. At
	// least one must have succeeded.
	ok := 0
	for _, r := range results {
		if r.err == nil {
			ok++
			continue
		}
		// Or, since its run started after the winner's, it found the task
		// busy (Decision 29).
		if !strings.Contains(r.out, "already") && !strings.Contains(r.out, "wisp: feat is busy: add run ") {
			t.Errorf("the losing add failed for another reason: %v\n%s", r.err, r.out)
		}
	}
	if ok == 0 {
		t.Fatalf("no add succeeded: %+v", results)
	}

	front := s.Path("worktrees/feat/frontend")
	if !s.HasRecord(front) {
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
	if b := s.Run(front, "git", "branch", "--show-current"); b != "feat" {
		t.Errorf("the worktree is on %q, want feat", b)
	}
	if wts := s.Run(s.Path("src/frontend"), "git", "worktree", "list", "--porcelain"); strings.Count(wts, "worktree ") != 2 {
		t.Errorf("want the main checkout and one worktree:\n%s", wts)
	}
	entries, _ := os.ReadDir(s.Path("worktrees/feat"))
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
	src := s.Repo("backend")

	_, stderr, code := s.WispSplit("add from a missing base ref", src, nil, "", "add", "X", "nosuchref", "--no-attach")
	if code != 1 {
		t.Errorf("exit code %d, want 1\n%s", code, stderr)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "wisp: creating the backend worktree: ") {
		t.Errorf("last line %q, want it to start wisp: creating the backend worktree: ", last)
	}
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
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
	if testkit.Exists(s.Path("worktrees/X")) {
		t.Error("the task folder was left behind")
	}
}

// An add of a new task whose folder is there, and isn't a task's, is a
// conflict, and records and makes nothing.
func TestAddingToAFolderThatIsntATaskIsAConflict(t *testing.T) {
	w := testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	folder := filepath.Join(w.Home, "tasks", "Z")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	failsSaying(t, t.TempDir(), folder+" exists and isn't a task's folder", "add", "Z", "--repos", "backend", "--no-attach")

	st, err := sqlite.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree"} {
		var n int
		if err := st.DB.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE name = 'Z'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d %s rows for Z, want none", n, table)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the refused add left %d entries in %s, want none", len(entries), folder)
	}
}

// pauseAdd is the failpoint that pauses wisp add's run after this step.
func pauseAdd(step string) string { return "WISP_FAIL_ACTIVITY=add/" + step + "=pause" }

// countWhere counts the rows of table whose name is name.
func (s *sandbox) countWhere(table, name string) string {
	s.T.Helper()
	return s.query("SELECT count(*) FROM " + table + " WHERE name = '" + name + "'")
}

// Ctrl-C before an add completes undoes it (Decisions 13 and 24): no
// worktree, branch, record, folder or session is left. The worktree goes
// into the trash, so a file git ignores that you put in it meanwhile
// isn't deleted with it (ruling 156).
func TestCtrlCDuringAddUndoesIt(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	w := s.startIn(src, []string{pauseAdd("windows")}, "add", "X", "--no-attach")
	pause := s.waitForPause()
	if !s.HasSession("X") {
		t.Fatal("paused after windows, but X's session isn't running")
	}
	s.Write("src/backend/.git/info/exclude", "node_modules/\n")
	s.Write("worktrees/X/backend/node_modules/dep.js", "mine\n")
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing windows, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: add of X undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancelled line:\n%s", code, out)
	}
	if testkit.Exists(s.Path("worktrees/X/backend")) {
		t.Error("the worktree is still there")
	}
	if b := s.Run(src, "git", "branch", "--list", "X"); b != "" {
		t.Errorf("branch X is still there: %q", b)
	}
	for _, table := range []string{"task", "worktree"} {
		if n := s.countWhere(table, "X"); n != "0" {
			t.Errorf("%s %s rows for X, want none", n, table)
		}
	}
	if n := s.query("SELECT count(*) FROM session WHERE tmux_name = 'X'"); n != "0" {
		t.Errorf("%s session rows for X, want none", n)
	}
	if testkit.Exists(s.Path("worktrees/X")) {
		t.Error("the task folder is still there")
	}
	if s.HasSession("X") {
		t.Error("X's session is still running")
	}
	if got := s.query("SELECT state FROM workflow_run"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
	if kept, _ := filepath.Glob(s.Path("worktrees/.trash/backend-X-*/node_modules/dep.js")); len(kept) != 1 {
		t.Errorf("the trash holds %q of the ignored file, want it once", kept)
	}
}

// wispd dying mid-add leaves the add's run interrupted; the next wispd
// finishes it as it starts (F3), and wisp add, reaching it again, ends as
// the run does. The next add then finds the task as that run left it.
func TestAnAddCutShortIsFinishedByTheNextWispd(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	s.Repo("frontend")
	s.StartWispd()
	old := s.Wispd
	w := s.startIn(src, []string{"WISP_FAIL_ACTIVITY=add/checkout:backend=die"}, "add", "X", "--no-attach")
	if code := old.ExitCode(t); code != -1 {
		t.Fatalf("wispd exited %d, want -1: killed at X's checkout", code)
	}
	if got := s.query("SELECT state FROM workflow_run"); got != "running" {
		t.Fatalf("the add is %q, want running: cut short", got)
	}
	id := s.query("SELECT display_id FROM workflow_run")
	s.RestartWispd() // what launchd does
	if out, code := w.wait(); code != 0 {
		t.Fatalf("wisp add exited %d once the next wispd finished its run:\n%s", code, out)
	}
	// wispd, not the next command, finishes it now (F3): its log says so,
	// and no command says it finished one cut short.
	if want := "wispd: resuming " + id + " (add of X)"; !strings.Contains(s.Wispd.Log(), want) {
		t.Errorf("wispd's log doesn't say %q:\n%s", want, s.Wispd.Log())
	}

	_, stderr, code := s.WispSplit("the next add", s.Home, nil, "", "add", "X", "--repos", "frontend", "--no-attach")
	if code != 0 {
		t.Fatalf("the next add exited %d:\n%s", code, stderr)
	}
	if strings.Contains(stderr, "cut short") {
		t.Errorf("the next add says it finished one cut short:\n%s", stderr)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if !s.HasRecord(s.Path("worktrees/X/" + repo)) {
			t.Errorf("no record for X's %s: %v", repo, s.listAll())
		}
	}
	if !s.HasSession("X") {
		t.Error("X's session isn't running")
	}
	windows := s.windowsOf("X")
	if len(windows) != 2 || windows["backend:terminal"] == "" || windows["frontend:terminal"] == "" {
		t.Errorf("X's windows are %v, want one terminal for each repo", windows)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run"); got != "completed,completed" {
		t.Errorf("the runs are %q, want both completed", got)
	}
}

// addRunOn records an add run on the task name in state, with its lock,
// as one cut short would leave it: n numbers its fixed id, and owner is
// its owner (zero for none). It returns the run's display id.
func (s *sandbox) addRunOn(n int, name, state string, owner run.Owner) string {
	s.T.Helper()
	id := fmt.Sprintf("qid::run:01937000-0000-7000-8000-0000000000c%d", n)
	reason, parkedSeq := any(nil), any(nil)
	if state == "parked" {
		reason, parkedSeq = "conflict: something changed", 2
	}
	pid, started := any(nil), any(nil)
	if owner != (run.Owner{}) {
		pid, started = owner.PID, owner.Started
	}
	at := sqlite.Stamp(time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC))
	s.SQL(`INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, caller, state, reason, parked_seq,
			owner_pid, owner_started, epoch, started_at, updated_at)
		VALUES (?, ?, 'add', 1, (SELECT id FROM task WHERE name = ?), ?, '{"kind":"user"}', ?, ?, ?, ?, ?, 1, ?, ?)`,
		id, qid.Qid(id).DisplayID(), name, name, state, reason, parkedSeq, pid, started, at, at)
	for i, step := range []string{"records", "windows"} {
		s.SQL(`INSERT INTO workflow_activity (run_id, seq, name, kind, state, attempts) VALUES (?, ?, ?, 'local', ?, ?)`,
			id, i+1, step, map[int]string{0: "done", 1: "pending"}[i], 1-i)
	}
	s.SQL(`INSERT INTO workflow_lock (key, run_id) VALUES ((SELECT id FROM task WHERE name = ?), ?)`, name, id)
	return qid.Qid(id).DisplayID()
}

// taskWithRun makes the task name with a worktree of backend, and gives it
// an add run in state, owned by owner; it gives the run's display id.
func (s *sandbox) taskWithRun(n int, name, state string, owner run.Owner) string {
	s.T.Helper()
	if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
		s.T.Fatalf("wisp add %s: %v\n%s", name, err, out)
	}
	return s.addRunOn(n, name, state, owner)
}

// A task whose run parked takes no other run until you act on it
// (Decision 14): the add says so and changes nothing.
func TestAddToATaskWithAParkedRunSaysSo(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	id := s.taskWithRun(1, "K", "parked", run.Owner{})
	_, stderr, code := s.WispSplit("add to K", s.Home, nil, "", "add", "K", "--repos", "frontend", "--no-attach")
	if want := "wisp: K has a parked add run: wisp workflow show " + id + "\n"; code != 1 || stderr != want {
		t.Errorf("exit %d, said:\n%s\nwant exit 1 saying %q", code, stderr, want)
	}
	if s.HasRecord(s.Path("worktrees/K/frontend")) || testkit.Exists(s.Path("worktrees/K/frontend")) {
		t.Error("the add went on: K has a frontend")
	}
	if n := s.query("SELECT count(*) FROM workflow_run"); n != "2" {
		t.Errorf("%s runs, want two: the add that made K and the parked one", n)
	}
}

// Two adds of one new name at once (Decision 30): one makes the task, the
// other fails at records with today's message and undoes nothing, so the
// winner's worktree and records stay. Which of them gets to records first
// is a race; a second add that checks after the winner's records is
// stopped, or finds the repo in the task, before its run starts, so this
// tries a few names until a loser fails at records.
func TestTwoAddsOfOneNewNameDontUndoEachOther(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	// The database is made first: two wisps making it at once is another race.
	if out, err := s.Wisp(s.Home, "list"); err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	atRecords := false
	for round := 0; round < 5 && !atRecords; round++ {
		name := fmt.Sprintf("Y%d", round)
		type result struct {
			stderr string
			code   int
		}
		results := make([]result, 2)
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, stderr, code := s.WispSplit("add "+name, src, nil, "", "add", name, "--no-attach")
				results[i] = result{stderr, code}
			}()
		}
		wg.Wait()
		var lost []result
		for _, r := range results {
			if r.code != 0 {
				lost = append(lost, r)
			}
		}
		if len(lost) > 1 {
			t.Fatalf("%s: both adds failed: %+v", name, results)
		}
		wt := s.Path("worktrees/" + name + "/backend")
		if !s.HasRecord(wt) {
			t.Fatalf("%s: the winner's record is gone: %v", name, s.listAll())
		}
		if b := s.Run(wt, "git", "branch", "--show-current"); b != name {
			t.Errorf("%s: the winner's worktree is on %q", name, b)
		}
		if n := s.countWhere("task", name); n != "1" {
			t.Errorf("%s: %s tasks, want 1", name, n)
		}
		if !s.HasSession(name) {
			t.Errorf("%s: the winner's session isn't running", name)
		}
		// A local activity that failed stays pending, with its error.
		failed := s.query("SELECT a.name FROM workflow_run r JOIN workflow_activity a ON a.run_id = r.id " +
			"WHERE r.task = '" + name + "' AND r.state = 'failed' AND coalesce(a.error, '') != ''")
		want := "wisp: worktree 'backend/" + name + "' already exists\n"
		switch {
		case len(lost) == 0:
			// It checked after the winner's records: backend was in the task.
			t.Logf("%s: the second add found backend in the task already: %+v", name, results)
		case failed == "records":
			atRecords = true
			if lost[0].stderr != want {
				t.Errorf("%s: the loser said:\n%s\nwant %q", name, lost[0].stderr, want)
			}
		case failed == "":
			t.Logf("%s: the loser was stopped before its run: %s", name, lost[0].stderr)
		default:
			t.Errorf("%s: the loser failed at %s, want records:\n%s", name, failed, lost[0].stderr)
		}
	}
	if !atRecords {
		t.Error("no loser reached records in 5 tries")
	}
}

// An add finishes deleting what a remove left in the trash: it pokes
// wispd's purge chore, which runs wisp _purge as wispd's child at
// background priority, and _purge logs to purge.log. The sandbox's wispd
// runs no chore on a timer (WISP_TEST_CHORES=manual), so only the poke
// purges here.
func TestAnAddFinishesThePurgeARemoveLeft(t *testing.T) {
	s := newSandbox(t, "")
	src := s.Repo("backend")
	s.Write("worktrees/.trash/backend-old-20260101-000000/left.txt", "x")
	if out, err := s.Wisp(src, "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the purge to empty the trash", func() bool { return !testkit.Exists(s.Path("worktrees/.trash/backend-old-20260101-000000")) })
	if !testkit.Exists(s.Path("state/wisp/logs/purge.log")) {
		t.Error("no purge.log: the purge wasn't wisp _purge")
	}
}

// wisp add and wisp rename check the request's own words before the
// config, as wisp always has: with a config.toml that won't load, a bad
// name, or an add with no --repos outside a repo, is still the error
// said, and exits 1. A missing brief is read first, before wispd's repo
// check (Decision 22).
func TestABadNameOrNoRepoComesBeforeABrokenConfig(t *testing.T) {
	w := testkit.IsolatedState(t)
	if err := os.WriteFile(filepath.Join(w.Home, ".config", "wisp", "config.toml"), []byte("tasks_dir = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nowhere := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nowhere)) // no repo around it
	const badName = "invalid name 'a b': must contain only alphanumeric characters, hyphens, and underscores"
	const noRepo = "wisp add must be run from within a git repository, or name repos with --repos"
	failsSaying(t, nowhere, badName, "add", "a b", "--repos", "backend", "--no-attach")
	failsSaying(t, nowhere, badName, "rename", "feat-x", "a b")
	failsSaying(t, nowhere, noRepo, "add", "feat-x", "--no-attach")
	failsSaying(t, nowhere, noRepo, "add", "a b", "--no-attach")
	missing := filepath.Join(nowhere, "brief.md")
	failsSaying(t, nowhere, "reading the brief: open "+missing+": no such file or directory", "add", "feat-x", "--brief", missing, "--no-attach")
}
