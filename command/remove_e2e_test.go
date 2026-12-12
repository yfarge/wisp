package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
)

// A task with backend and frontend, made from src/backend.
func taskSandbox(t *testing.T, config string) *sandbox {
	s := newSandbox(t, config)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "ENG-1", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s
}

func TestRemovingARepoFromItsOwnWindowInATaskFinishes(t *testing.T) {
	s := taskSandbox(t, "")
	wt := s.path("worktrees/ENG-1/backend")

	s.typeIn(s.pane("ENG-1", "backend:terminal"), s.bin+" remove --force backend") // the repo, from inside the task

	s.waitFor("backend's record to go", func() bool { return !s.hasRecord(wt) })
	s.waitFor("backend's worktree to go", func() bool { return !exists(wt) })
	if !s.hasRecord(s.path("worktrees/ENG-1/frontend")) {
		t.Error("frontend's record went too")
	}
	s.pane("ENG-1", "frontend:terminal")
}

// offRangeBlock gives ENG-1 the port block numbered 4400, ports
// 64000–64009, well away from the blocks of real worktrees, so the test's
// lsof never looks at them.
func (s *sandbox) offRangeBlock() {
	s.sql(`INSERT INTO port_block (task_id, number, assigned_at) SELECT id, 4400, '2026-12-01T00:00:00.000000000Z' FROM task WHERE name = 'ENG-1'`)
}

// listenOn starts a server listening on port 64002, in dir ("" for the
// test's own folder), and gives a channel closed once it exits. It
// listens until its stdin closes, so the test ends it without a signal.
// Only the goroutine here waits for it.
func listenOn(t *testing.T, dir string) <-chan struct{} {
	t.Helper()
	server := exec.Command("python3", "-c", `import socket,sys
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", 64002)); s.listen(); print("up", flush=True); sys.stdin.read()`)
	server.Dir = dir
	stdin, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := server.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = server.Wait(); close(exited) }() // the exit status is irrelevant
	t.Cleanup(func() { stdin.Close(); <-exited })
	buf := make([]byte, 3)
	if _, err := stdout.Read(buf); err != nil {
		t.Fatalf("the test server didn't start: %v", err)
	}
	return exited
}

func TestRemovingOneRepoOfATaskLeavesTheOthersServersRunning(t *testing.T) {
	s := taskSandbox(t, "")
	s.offRangeBlock()
	exited := listenOn(t, "")

	if out, err := s.wisp(s.home, "remove", "--force", "ENG-1/backend"); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	select {
	case <-exited:
		t.Error("removing backend stopped a server in the task's port block, which frontend still uses")
	default:
	}
}

// A session that only has the task's name keeps running when the task
// goes, so a remove run from inside it doesn't hand off: it runs in the
// foreground, where it says it left the session, and the client stays on
// it rather than being switched away.
func TestRemovingFromAnUntaggedSessionRunsInTheForeground(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("set-option", "-u", "-t", "=X:", "@ws_session") // as a session made before tags
	s.tmux("new-session", "-d", "-s", "other", "-c", s.home)
	s.attach("other")
	s.tmux("switch-client", "-t", "=X")

	s.typeIn(s.pane("X", "backend:terminal"), s.bin+" remove --force X > $HOME/remove.out 2>&1; touch $HOME/removed")
	s.waitFor("the remove to end", func() bool { return exists(s.path("removed")) })

	out, _ := os.ReadFile(s.path("remove.out"))
	if !strings.Contains(string(out), "wisp: left the session X as it is: it isn't tagged with X's id\n") {
		t.Errorf("the remove didn't say it left the session:\n%s", out)
	}
	if strings.Contains(string(out), "finishing in the background") {
		t.Errorf("the remove handed off:\n%s", out)
	}
	if got := s.tmux("list-clients", "-F", "#{client_session}"); got != "X" {
		t.Errorf("the client is on %q, want it left on X", got)
	}
	if s.hasRecord(s.path("worktrees/X/backend")) {
		t.Error("X/backend's record is still there")
	}
}

// A server started in a worktree runs there still when the remove's
// listeners step looks for it, though the worktree has moved into the
// trash: removing the whole task stops it, and frees the block for the
// next task.
func TestRemovingATaskStopsAServerInItsWorktree(t *testing.T) {
	s := taskSandbox(t, "")
	s.offRangeBlock()
	exited := listenOn(t, s.path("worktrees/ENG-1/backend"))

	out, err := s.wisp(s.home, "remove", "--force", "ENG-1")
	if err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatalf("the server in ENG-1's backend worktree still runs after the remove:\n%s", out)
	}
	if strings.Contains(out, "left process") {
		t.Errorf("the remove says it left the task's own server running:\n%s", out)
	}
}

// A remove from inside the session it stops runs in a detached _run
// (Decision 26): its output goes to runs.log, and a failure shows in tmux
// with Decision 11's text.
func TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown(t *testing.T) {
	s := newSandbox(t, "teardown = [\"echo boom-from-the-hook; exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.attach("feat")

	s.typeIn(s.pane("feat", "backend:terminal"), s.bin+" remove --force feat")

	log := s.path("state/wisp/logs/runs.log")
	s.waitFor("the hook's output in runs.log", func() bool {
		b, _ := exec.Command("cat", log).Output()
		return strings.Contains(string(b), "boom-from-the-hook")
	})
	var id string
	s.waitFor("the remove's run", func() bool {
		id = s.query("SELECT display_id FROM workflow_run WHERE workflow = 'remove'")
		return id != ""
	})
	// Decision 11's text, with teardown's error.
	shown := func(l string) bool {
		return strings.Contains(l, "wisp: couldn't finish remove of feat: ") && strings.Contains(l, "exit status 3") &&
			strings.HasSuffix(l, "; wisp workflow show "+id)
	}
	s.waitFor("tmux to show the failure", func() bool {
		out, _ := s.try(s.home, "tmux", "-L", s.sock, "show-messages")
		return slices.ContainsFunc(strings.Split(out, "\n"), shown)
	})
	// tmux is told before main.go writes the error, so wait for its line.
	var lines []string
	s.waitFor("the error as runs.log's last line", func() bool {
		b, _ := exec.Command("cat", log).Output()
		lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		return strings.HasPrefix(lines[len(lines)-1], "wisp: ")
	})
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, " running remove of feat (run "+id+")") }) {
		t.Errorf("runs.log lacks the run's \"<time> running remove of feat (run %s)\" line:\n%s", id, strings.Join(lines, "\n"))
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) {
		t.Error("the record went, though the hook failed")
	}
	s.waitForDetached()
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "failed" {
		t.Errorf("the run is %q, want failed", got)
	}
}

// A remove from inside the session it stops hands its run off to a
// detached _run, and says which run (Decision 26), before the session
// goes. The run is paused before it stops the session, so the line can be
// read first.
func TestRemovingFromInsideTheSessionHandsOff(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.attach("feat")
	t.Cleanup(s.removePauses) // a failure below leaves the detached run paused
	out := s.path("remove.out")

	s.typeIn(s.pane("feat", "backend:terminal"),
		"env "+pauseRemove("teardown:backend")+" "+s.bin+" remove feat >"+out+".tmp 2>&1; mv "+out+".tmp "+out)

	pause := s.waitForPause()
	s.waitFor("the remove's output", func() bool { return exists(out) })
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'remove'")
	want := "wisp: removing feat/backend\nwisp: finishing in the background: wisp workflow show " + id +
		" (log: " + s.path("state/wisp/logs/runs.log") + ")\n"
	if string(b) != want {
		t.Errorf("wisp remove said:\n%s\nwant:\n%s", b, want)
	}
	os.Remove(pause)
	s.waitForDetached()
	if s.hasRecord(s.path("worktrees/feat/backend")) || exists(s.path("worktrees/feat")) {
		t.Error("feat is still there")
	}
	if s.hasSession("feat") {
		t.Error("feat's session is still running")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// pauseRemove is the failpoint that pauses wisp remove's run after this
// step.
func pauseRemove(step string) string { return "WISP_FAIL_ACTIVITY=remove/" + step + "=pause" }

// tornDownSandbox has the task X with backend, whose teardown adds a line
// to $HOME/torn-down each time it runs.
func tornDownSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "teardown = [\"echo x >> $HOME/torn-down\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s
}

// gone checks that X is gone: its record, its worktree, its folder and its
// session.
func (s *sandbox) gone(name string) {
	s.t.Helper()
	if s.hasRecord(s.path("worktrees/"+name+"/backend")) || exists(s.path("worktrees/"+name)) {
		s.t.Errorf("%s's record or folder is still there", name)
	}
	if s.hasSession(name) {
		s.t.Errorf("%s's session is still running", name)
	}
}

// A terminal closed mid-remove, past the trash, leaves the run with no
// owner (Decision 13). wisp list shows it interrupted, and the next wisp
// remove of the task finishes it (Decision 12) without running teardown
// again.
func TestAHungUpRemoveIsFinishedByTheNextCommand(t *testing.T) {
	s := tornDownSandbox(t)
	w := s.start([]string{pauseRemove("trash:backend")}, "remove", "X")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP)
	os.Remove(pause)
	if out, code := w.wait(); code == 0 {
		t.Errorf("the hung-up remove exited 0:\n%s", out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'remove'")
	if got := s.query("SELECT state, owner_pid IS NULL FROM workflow_run WHERE workflow = 'remove'"); got != "running|1" {
		t.Fatalf("the run is %q, want running with no owner", got)
	}
	if out, err := s.wisp(s.home, "list"); err != nil || !strings.Contains(out, "remove interrupted") {
		t.Errorf("wisp list: %v, want it to show the remove interrupted:\n%s", err, out)
	}

	_, stderr, code := s.wispSplit("the next remove", s.home, nil, "", "remove", "X")
	if code != 0 {
		t.Fatalf("the next remove exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the remove of X that was cut short (run " + id + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("the next remove said:\n%s\nwant it to start %q", stderr, want)
	}
	s.gone("X")
	if b, _ := os.ReadFile(s.path("torn-down")); string(b) != "x\n" {
		t.Errorf("teardown ran %d times, want once", strings.Count(string(b), "x"))
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'remove'"); got != "completed" {
		t.Errorf("the remove runs are %q, want one, completed", got)
	}
}

// Ctrl-C once the worktree is in the trash can't undo the remove, so it
// finishes (Decision 13).
func TestCtrlCAfterTheTrashFinishesTheRemove(t *testing.T) {
	s := tornDownSandbox(t)
	w := s.start([]string{pauseRemove("trash:backend")}, "remove", "X")
	pause := s.waitForPause()
	w.signal(os.Interrupt)
	w.waitForLine("wisp: past the point of no return; finishing")
	os.Remove(pause)
	if out, code := w.wait(); code != 0 {
		t.Errorf("exit %d, want 0:\n%s", code, out)
	}
	s.gone("X")
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// A SIGINT to wisp alone during teardown, as wisp workflow's own Cancel
// would be, lets teardown finish, then undoes the remove: the worktree,
// its record and the session stay, and it says teardown ran. (Ctrl-C in
// a terminal reaches teardown too: see
// TestCtrlCFromTheTerminalDuringTeardownCancelsTheRemove.)
func TestCtrlCDuringTeardownUndoesTheRemove(t *testing.T) {
	// Teardown waits for go-on, for 20s at most, so it never outlives the
	// test.
	s := newSandbox(t, "teardown = [\"touch $HOME/tearing; i=0; while [ ! -e $HOME/go-on ] && [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	w := s.start(nil, "remove", "X")
	// Registered after start's, so it runs first: a failure below still
	// lets teardown, and so the wisp, end.
	t.Cleanup(func() { s.write("go-on", "") })
	s.waitFor("teardown to start", func() bool { return exists(s.path("tearing")) })
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing teardown:backend, then undoing")
	s.write("go-on", "")
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: remove of X undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancelled line:\n%s", code, out)
	}
	if !strings.Contains(out, "wisp: teardown ran in X/backend; wisp setup X sets it up again\n") {
		t.Errorf("the remove doesn't say teardown ran:\n%s", out)
	}
	wt := s.path("worktrees/X/backend")
	if !s.hasRecord(wt) || !exists(wt) {
		t.Error("the worktree or its record went")
	}
	if !s.hasSession("X") {
		t.Error("X's session stopped")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// Ctrl-C in a terminal goes to its whole foreground process group, which
// teardown shares with wisp (ruling 170): teardown stops part-way, and
// the remove is undone as cancelled, not failed with teardown's error.
// The test starts wisp in a process group of its own and signals that
// group, as the terminal would.
func TestCtrlCFromTheTerminalDuringTeardownCancelsTheRemove(t *testing.T) {
	// Teardown reads hold, a FIFO the test holds open, so it can't end
	// until the signal stops it. If a shell gets a SIGINT while it waits
	// on a command, and that command then exits normally, the shell goes
	// on with its script. So the signal goes out only once teardown is
	// in cat, which can't exit normally while the test holds the FIFO.
	s := newSandbox(t, "teardown = [\"cat $HOME/hold > /dev/null; touch $HOME/torn-down\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	h := newHold(t, s.path("hold"))
	w := s.startGroup(nil, "remove", "X")
	// Registered after start's, so it runs first: a failure below still
	// lets teardown, and so the wisp, end.
	t.Cleanup(h.release)
	s.waitFor("teardown to read hold", h.readerOpen)
	w.signalGroup(syscall.SIGINT)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: remove of X undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancelled line:\n%s", code, out)
	}
	if !strings.Contains(out, "wisp: teardown:backend failed: teardown command failed (") || !strings.Contains(out, "signal: interrupt\n") {
		t.Errorf("the remove doesn't say teardown was stopped:\n%s", out)
	}
	if exists(s.path("torn-down")) {
		t.Error("teardown ran to its end; want it stopped by the Ctrl-C")
	}
	wt := s.path("worktrees/X/backend")
	if !s.hasRecord(wt) || !exists(wt) {
		t.Error("the worktree or its record went")
	}
	if !s.hasSession("X") {
		t.Error("X's session stopped")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// hold is a FIFO that a command reads to its end: the command blocks
// until the test releases it.
type hold struct {
	path string
	w    *os.File // the test's write end, once a reader has the FIFO open
}

// newHold makes the FIFO at path.
func newHold(t *testing.T, path string) *hold {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return &hold{path: path}
}

// readerOpen reports whether a reader has the FIFO open. Opening a FIFO
// for writing without blocking fails until a reader has it open. Once
// that open succeeds, the test keeps the write end, and the reader
// blocks in read until release.
func (h *hold) readerOpen() bool {
	if h.w != nil {
		return true
	}
	f, err := os.OpenFile(h.path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	h.w = f
	return true
}

// release lets every reader, now or later, read to the end. While the
// test holds both ends, no open of the FIFO blocks; it then puts an empty
// file in the FIFO's place, and closes its ends, so a reader of the FIFO
// reads to the end and a later reader opens the empty file.
func (h *hold) release() {
	r, err := os.OpenFile(h.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		defer r.Close()
		if h.w == nil {
			h.w, _ = os.OpenFile(h.path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		}
	}
	if err := os.WriteFile(h.path+".empty", nil, 0o600); err == nil {
		_ = os.Rename(h.path+".empty", h.path)
	}
	if h.w != nil {
		_ = h.w.Close()
	}
}

// taskIDOf is the id of the task called name.
func (s *sandbox) taskIDOf(name string) string {
	s.t.Helper()
	return s.query("SELECT id FROM task WHERE name = '" + name + "'")
}

// runsTagged checks that the session name runs, tagged with the task id,
// and has these windows, among others.
func (s *sandbox) runsTagged(name, id string, windows ...string) {
	s.t.Helper()
	if !s.hasSession(name) {
		s.t.Fatalf("%s's session isn't running", name)
	}
	if tag := s.tmux("show-options", "-v", "-t", "="+name+":", "@ws_session"); tag != id {
		s.t.Errorf("%s's session is tagged %q, want its task's id %q", name, tag, id)
	}
	open := s.windowsOf(name)
	for _, w := range windows {
		if open[w] == "" {
			s.t.Errorf("%s has no %s window: %v", name, w, open)
		}
	}
}

// A teardown that writes into the worktree is new work: the remove of the
// whole task finds it at the trash, its pivot, and undoes the stop, so the
// task's session runs again as it was, and the worktree keeps the file
// (ruling 169).
func TestATeardownThatWritesInTheWorktreeBringsTheSessionBack(t *testing.T) {
	s := newSandbox(t, "teardown = [\"echo x > teardown.out\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "X", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	id := s.taskIDOf("X")

	_, stderr, code := s.wispSplit("wisp remove", s.home, nil, "", "remove", "X")
	run := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'remove'")
	want := "wisp: undid the remove of X (run " + run + ")\n" +
		"wisp: X/backend has 1 uncommitted change; push or commit them, archive it (wisp archive), or pass --force\n"
	if code != 1 || !strings.HasSuffix(stderr, want) {
		t.Errorf("exit %d, want 1 ending:\n%s\nit said:\n%s", code, want, stderr)
	}
	s.runsTagged("X", id, "backend:terminal")
	wt := s.path("worktrees/X/backend")
	if !s.hasRecord(wt) || !exists(filepath.Join(wt, "teardown.out")) {
		t.Error("the worktree, its record or teardown's file went")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "failed" {
		t.Errorf("the run is %q, want failed", got)
	}
}

// Ctrl-C after one repo's windows closed, before the trash, opens them
// again in the task's session, which kept running.
func TestCtrlCAfterTheStopOpensTheReposWindowsAgain(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("ENG-1")
	w := s.start([]string{pauseRemove("stop")}, "remove", "ENG-1/frontend")
	pause := s.waitForPause()
	if open := s.windowsOf("ENG-1"); open["frontend:terminal"] != "" {
		t.Fatalf("paused after stop, but frontend's window is open: %v", open)
	}
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing stop, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: remove of ENG-1 undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancelled line:\n%s", code, out)
	}
	s.runsTagged("ENG-1", id, "backend:terminal", "frontend:terminal")
	wt := s.path("worktrees/ENG-1/frontend")
	if !s.hasRecord(wt) || !exists(wt) {
		t.Error("frontend's worktree or record went")
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// Ctrl-C after the whole task's session stopped, before the trash, brings
// the session back from its snapshot, tagged, with its windows.
func TestCtrlCAfterTheStopBringsTheSessionBack(t *testing.T) {
	s := taskSandbox(t, "")
	id := s.taskIDOf("ENG-1")
	w := s.start([]string{pauseRemove("stop")}, "remove", "ENG-1")
	pause := s.waitForPause()
	if s.hasSession("ENG-1") {
		t.Fatal("paused after stop, but ENG-1's session runs")
	}
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing stop, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: remove of ENG-1 undone\n") {
		t.Errorf("exit %d, want 1 ending with the cancelled line:\n%s", code, out)
	}
	s.runsTagged("ENG-1", id, "backend:terminal", "frontend:terminal")
	for _, repo := range []string{"backend", "frontend"} {
		if wt := s.path("worktrees/ENG-1/" + repo); !s.hasRecord(wt) || !exists(wt) {
			t.Errorf("%s's worktree or record went", repo)
		}
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'remove'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// A remove of a whole task says, for each repo in turn, that its files are
// being deleted, then, for each in turn, that it was removed (preflight
// finding 30).
func TestRemovingATaskSaysWhatItDeletesThenWhatItRemoved(t *testing.T) {
	s := taskSandbox(t, "")
	stdout, stderr, code := s.wispSplit("wisp remove", s.home, nil, "", "remove", "ENG-1")
	if code != 0 {
		t.Fatalf("wisp remove exited %d:\n%s%s", code, stdout, stderr)
	}
	deleting := "wisp: deleting its files in the background (log: " + s.path("state/wisp/logs/purge.log") + ")\n"
	want := deleting + deleting + "wisp: removed ENG-1/backend\nwisp: removed ENG-1/frontend\n"
	if stdout != want {
		t.Errorf("wisp remove said:\n%s\nwant:\n%s", stdout, want)
	}
}

// An agent's remove runs as the agent, with its scope: a worktree it added
// to its own task goes, by a run it started; the task and its session
// stay.
func TestAnAgentsRemoveOfItsOwnAddedWorktreeStillWorks(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	agent := s.pane("feat", "agent")
	if out, err := s.asAgentIn(agent, s.path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}

	if out, err := s.asAgentIn(agent, s.home, nil, "remove", "feat/frontend"); err != nil {
		t.Fatalf("the agent's wisp remove feat/frontend: %v\n%s", err, out)
	}
	if s.hasRecord(s.path("worktrees/feat/frontend")) || exists(s.path("worktrees/feat/frontend")) {
		t.Error("frontend is still there")
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) || !s.hasSession("feat") {
		t.Error("backend or the session went too")
	}
	if got := s.query("SELECT state, json_extract(caller, '$.kind') FROM workflow_run WHERE workflow = 'remove'"); got != "completed|agent" {
		t.Errorf("the remove run is %q, want completed, started by the agent", got)
	}
}

// An agent's remove of a worktree its task's agents didn't add is refused
// before any run starts, and changes nothing.
func TestAnAgentsRemoveOfAWorktreeItDidntAddIsRefused(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	args := []string{"remove", "feat/frontend"}
	out, err := s.asAgentIn(s.pane("feat", "agent"), s.home, nil, args...)
	refused(t, args, out, err, "agents can't remove that worktree: their task's agents didn't add it; ask the user")
	wt := s.path("worktrees/feat/frontend")
	if !s.hasRecord(wt) || !exists(wt) {
		t.Error("frontend went")
	}
	if n := s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'remove'"); n != "0" {
		t.Errorf("%s remove runs, want none", n)
	}
}

func TestAMainCheckoutInTheWorktreeDirIsNotAdopted(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	clone := s.path("worktrees/backend/old")
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), clone)

	if out, err := s.wisp(s.home, "import"); err != nil {
		t.Fatalf("wisp import: %v\n%s", err, out)
	}
	if s.hasRecord(clone) {
		t.Error("wisp adopted a main checkout as a worktree")
	}
}

func TestRemoveRefusesAMainCheckout(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "old", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	// A record from before wisp stopped adopting main checkouts: its
	// folder now holds a whole repository.
	wt := s.path("worktrees/old/backend")
	s.run(s.path("src/backend"), "git", "worktree", "remove", "--force", wt)
	s.run(s.home, "git", "clone", "-q", s.path("origin/backend.git"), wt)
	s.tmux("kill-session", "-t", "=old")

	out, err := s.wisp(s.home, "remove", "--force", "old")
	if err == nil || !strings.Contains(out, "main checkout") {
		t.Errorf("wisp remove: err = %v, want a refusal naming the main checkout\n%s", err, out)
	}
	if !exists(filepath.Join(wt, ".git", "HEAD")) {
		t.Error("the repository went")
	}
}

// A task named like a repo would make <task>/<repo> read either way round.
func TestATaskCantBeNamedLikeARepo(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	out, err := s.wisp(s.path("src/backend"), "add", "frontend", "--repos", "backend,frontend", "--no-attach")
	if err == nil || !strings.Contains(out, "repo") {
		t.Errorf("wisp add frontend --repos …: err = %v, want a refusal\n%s", err, out)
	}
}

// A repo already in some task counts too, though it isn't one of the repos
// being added: here backend, added from repo web.
func TestATaskCantBeNamedLikeARepoInAnotherTask(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "web", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add web --repos: %v\n%s", err, out)
	}
	s.repo("web")
	out, err := s.wisp(s.path("src/web"), "add", "backend", "--no-attach")
	if err == nil || !strings.Contains(out, "task") {
		t.Errorf("wisp add backend in repo web: err = %v, want a refusal\n%s", err, out)
	}
	list, _ := s.wisp(s.home, "list", "--all", "--json")
	if n := strings.Count(list, `"`+s.path("worktrees/web/backend")+`"`); n != 1 {
		t.Errorf("worktrees/web/backend has %d records, want 1 (the task's)\n%s", n, list)
	}
}

func TestATaskCantBeRenamedLikeARepo(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	out, err := s.wisp(s.home, "rename", "ENG-1", "backend")
	if err == nil || !strings.Contains(out, "repo") {
		t.Errorf("wisp rename ENG-1 backend: err = %v, want a refusal\n%s", err, out)
	}
}

// The owner's config shape: a repo's before-worktree-remove hook and
// nothing else. It still runs, as teardown, with the task's display id and
// qid, not ones inherited from where wisp runs, and the remove warns.
func TestAnOldRemoveHookRunsAsTeardown(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	config := s.path(".config/wisp/config.toml")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q.hooks]\nbefore-worktree-remove = [\"echo $WISP_TASK_DISPLAY_ID $WISP_TASK_QID > $HOME/torn-down\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	st := s.store()
	var id, displayID string
	if err := st.DB.QueryRow(`SELECT id, display_id FROM task WHERE name = 'feat'`).Scan(&id, &displayID); err != nil {
		t.Fatal(err)
	}
	st.Close()

	cmd := exec.Command(s.bin, "remove", "--force", "feat")
	cmd.Dir = s.home
	cmd.Env = append(append([]string{}, s.env...), "WISP_TASK_DISPLAY_ID=another-task", "WISP_TASK_QID=another-qid")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, stderr.String())
	}
	b, err := os.ReadFile(s.path("torn-down"))
	if err != nil {
		t.Fatalf("the old remove hook didn't run: %v", err)
	}
	if got, want := strings.TrimSpace(string(b)), displayID+" "+id; got != want {
		t.Errorf("teardown saw WISP_TASK_DISPLAY_ID and WISP_TASK_QID = %q, want the task's display id and qid %q", got, want)
	}
	want := "wisp: config: before-worktree-remove is now teardown; move it to teardown = [...] in [repos.\"" + s.path("origin/backend") + "\"], beside setup, in " + config + "\n"
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr doesn't warn with %q:\n%s", want, stderr.String())
	}
}

// With the owner's config shape, wisp rename still runs a repo's
// after-worktree-rename hook, with WISP_OLD_NAME, and doesn't warn about it.
func TestTheRenameHookStillRuns(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q.hooks]\nbefore-worktree-remove = [\"true\"]\nafter-worktree-rename = [\"echo $WISP_OLD_NAME $WISP_NAME > $HOME/renamed\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	for _, args := range [][]string{{"add", "feat", "--no-attach"}, {"archive", "feat"}} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}

	out, err := s.wisp(s.home, "rename", "feat", "feat2")
	if err != nil {
		t.Fatalf("wisp rename: %v\n%s", err, out)
	}
	b, err := os.ReadFile(s.path("renamed"))
	if err != nil {
		t.Fatalf("after-worktree-rename didn't run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(b)); got != "feat feat2" {
		t.Errorf("after-worktree-rename saw %q, want WISP_OLD_NAME feat and WISP_NAME feat2", got)
	}
	if strings.Contains(out, "after-worktree-rename") {
		t.Errorf("rename warns about after-worktree-rename:\n%s", out)
	}
}

// A failed teardown stops the remove: the worktree and its record stay.
func TestAFailedTeardownKeepsTheWorktree(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[repos.%q]\nteardown = [\"false\"]\n",
		s.path("worktrees"), s.path("origin/backend")))
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	wt := s.path("worktrees/feat/backend")

	out, err := s.wisp(s.home, "remove", "--force", "feat")
	if err == nil {
		t.Fatalf("wisp remove succeeded, though teardown failed:\n%s", out)
	}
	if !strings.Contains(out, "teardown command failed (false)") {
		t.Errorf("the remove failed for another reason:\n%s", out)
	}
	if !exists(wt) {
		t.Error("the worktree went, though teardown failed")
	}
	if !s.hasRecord(wt) {
		t.Error("the record went, though teardown failed")
	}
}

// Removing a task runs each repo's teardown once, in its worktree.
func TestRemovingATaskRunsEachTeardownOnce(t *testing.T) {
	s := taskSandbox(t, "teardown = [\"basename $PWD >> $HOME/torn-down\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")

	if out, err := s.wisp(s.home, "remove", "--force", "ENG-1"); err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	b, err := os.ReadFile(s.path("torn-down"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(b))
	sort.Strings(lines)
	if got := strings.Join(lines, " "); got != "backend frontend" {
		t.Errorf("teardown ran in %q, want backend and frontend once each", got)
	}
}

// The config's warnings print once for a remove, however many worktrees
// the task has.
func TestRemovingATaskWarnsAboutTheConfigOnce(t *testing.T) {
	s := taskSandbox(t, "[hooks]\nbefore-worktree-remove = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")

	out, err := s.wisp(s.home, "remove", "--force", "ENG-1")
	if err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	if n := strings.Count(out, "wisp: config: before-worktree-remove is now teardown"); n != 1 {
		t.Errorf("the warning printed %d times, want once:\n%s", n, out)
	}
}

// goneWorktree makes backend/feat and then deletes its worktree folder by
// hand, as prune's "worktree gone" finds it.
func goneWorktree(t *testing.T) *sandbox {
	// The base, so remove can tell the branch is merged.
	s := newSandbox(t, "default_base_ref = \"main\"\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat:")
	os.RemoveAll(s.path("worktrees/feat/backend"))
	return s
}

// Run from the repo, remove finds it though the worktree is gone: git
// forgets the worktree and the merged branch is deleted.
func TestRemoveDeletesTheBranchOfAWorktreeDeletedByHand(t *testing.T) {
	s := goneWorktree(t)
	src := s.path("src/backend")

	out, err := s.wisp(src, "remove", "--delete-branch", "feat")
	if err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	if b := s.run(src, "git", "branch", "--list", "feat"); b != "" {
		t.Errorf("kept branch feat, though it's merged\n%s", out)
	}
	if list := s.run(src, "git", "worktree", "list"); strings.Contains(list, "feat") {
		t.Errorf("git still lists the gone worktree:\n%s", list)
	}
}

// Run from elsewhere, with no other worktree of the repo to find it by,
// remove can't reach the branch, and says so.
func TestRemoveSaysWhyItKeptTheBranchOfAWorktreeDeletedByHand(t *testing.T) {
	s := goneWorktree(t)

	out, err := s.wisp(s.home, "remove", "--delete-branch", "feat")
	if err != nil {
		t.Fatalf("wisp remove: %v\n%s", err, out)
	}
	if !strings.Contains(out, "kept branch") || !strings.Contains(out, "backend") {
		t.Errorf("remove didn't say why it kept the branch:\n%s", out)
	}
}

// The picker removes with --allow-unpushed once you've confirmed the
// unpushed commits, which stay on the branch. remove still checks, at
// that moment, for uncommitted changes (an agent may have written some
// since the picker looked) and for commits on a detached HEAD, which no
// branch keeps.
func TestRemoveAllowingUnpushedCommitsStillRefusesToLoseWork(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	wt := s.path("worktrees/feat/backend")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on the branch")

	s.write("worktrees/feat/backend/new.txt", "an agent wrote this")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err == nil || !strings.Contains(out, "uncommitted") {
		t.Errorf("uncommitted changes: err %v, output %q; want a refusal", err, out)
	}
	os.Remove(filepath.Join(wt, "new.txt"))

	s.run(wt, "git", "checkout", "-q", "--detach")
	s.run(wt, "git", "commit", "-q", "--allow-empty", "-m", "on no branch")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err == nil || !strings.Contains(out, "detached") {
		t.Errorf("commits on a detached HEAD: err %v, output %q; want a refusal", err, out)
	}

	s.run(wt, "git", "checkout", "-q", "feat")
	if out, err := s.wisp(s.home, "remove", "--allow-unpushed", "feat/backend"); err != nil {
		t.Errorf("unpushed commits on the branch: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Error("the worktree is still there")
	}
}

// forgottenWorktree is a worktree whose worktree git has lost track of:
// its .git file points at an admin folder that isn't there.
func forgottenWorktree(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.path("worktrees/feat/backend")
}

// git can't say what's unsaved in a worktree it has lost track of, so
// remove refuses it without --force, and with --force removes it.
func TestRemoveForceRemovesAWorktreeGitHasLostTrackOf(t *testing.T) {
	s, wt := forgottenWorktree(t)
	os.RemoveAll(s.path("src/backend/.git/worktrees/backend"))

	if out, err := s.wisp(s.home, "remove", "feat/backend"); err == nil {
		t.Fatalf("removed without --force a worktree git can't check:\n%s", out)
	}
	if !s.hasRecord(wt) {
		t.Fatal("the refused remove dropped the record")
	}
	out, err := s.wisp(s.home, "remove", "--force", "feat/backend")
	if err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if s.hasRecord(wt) {
		t.Errorf("the worktree is still there\n%s", out)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", wt, err)
	}
	if s.hasSession("feat") {
		t.Error("its session is still running")
	}
}

// When the repo still records the worktree but the worktree's .git file
// points elsewhere (the repo moved, say), remove makes git forget it, so
// its branch is free again.
func TestRemoveForceFreesTheBranchOfAWorktreeThatLostItsRepo(t *testing.T) {
	s, wt := forgottenWorktree(t)
	s.write("worktrees/feat/backend/.git", "gitdir: "+s.path("moved/backend/.git/worktrees/backend")+"\n")
	src := s.path("src/backend")

	if out, err := s.wisp(src, "remove", "--force", "feat"); err != nil {
		t.Fatalf("wisp remove --force: %v\n%s", err, out)
	}
	if list := s.run(src, "git", "worktree", "list"); strings.Contains(list, wt) {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
	s.run(src, "git", "branch", "-D", "feat") // git no longer thinks it's checked out
}

// wisp remove <task> removes the whole task: each worktree, the folder and
// the session. --task, which it once needed, is still taken.
func TestRemoveTaskRemovesEveryWorktreeAndTheFolder(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.path("src/backend"), "add", "ENG-2", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}

	if out, err := s.wisp(s.home, "remove", "ENG-1"); err != nil {
		t.Fatalf("wisp remove ENG-1: %v\n%s", err, out)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if s.hasRecord(s.path("worktrees/ENG-1/" + repo)) {
			t.Errorf("%s's record is still there", repo)
		}
	}
	if exists(s.path("worktrees/ENG-1")) {
		t.Error("the task's folder is still there")
	}
	if s.hasSession("ENG-1") {
		t.Error("the task's session is still running")
	}

	if out, err := s.wisp(s.home, "remove", "--task", "ENG-2"); err != nil {
		t.Fatalf("wisp remove --task ENG-2: %v\n%s", err, out)
	}
	if s.hasRecord(s.path("worktrees/ENG-2/backend")) || exists(s.path("worktrees/ENG-2")) {
		t.Error("wisp remove --task left the task")
	}
}

// wisp remove <task>/<repo> removes that repo's worktree and windows; the
// task, its folder, its other worktrees and its session stay.
func TestRemoveOneWorktreeKeepsTheTask(t *testing.T) {
	s := taskSandbox(t, "")

	if out, err := s.wisp(s.home, "remove", "ENG-1/frontend"); err != nil {
		t.Fatalf("wisp remove ENG-1/frontend: %v\n%s", err, out)
	}
	if s.hasRecord(s.path("worktrees/ENG-1/frontend")) || exists(s.path("worktrees/ENG-1/frontend")) {
		t.Error("frontend's worktree is still there")
	}
	if !s.hasRecord(s.path("worktrees/ENG-1/backend")) || !exists(s.path("worktrees/ENG-1/backend")) {
		t.Error("backend's worktree went too")
	}
	if !s.hasSession("ENG-1") {
		t.Fatal("the task's session stopped")
	}
	s.pane("ENG-1", "backend:terminal")
	if windows := s.tmux("list-windows", "-t", "=ENG-1:", "-F", "#{window_name}"); strings.Contains(windows, "frontend:") {
		t.Errorf("frontend's windows are still open:\n%s", windows)
	}
}

func TestRemovingTheLastWorktreeRemovesTheTask(t *testing.T) {
	s := taskSandbox(t, "")

	for _, name := range []string{"ENG-1/frontend", "ENG-1/backend"} {
		if out, err := s.wisp(s.home, "remove", name); err != nil {
			t.Fatalf("wisp remove %s: %v\n%s", name, err, out)
		}
	}
	if out, _ := s.wisp(s.home, "list", "--all", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("tasks are left:\n%s", out)
	}
	if exists(s.path("worktrees/ENG-1")) {
		t.Error("the task's folder is still there")
	}
	if s.hasSession("ENG-1") {
		t.Error("the task's session is still running")
	}
}

// snapshotted is the task sandbox with a snapshot taken, and ENG-1's id.
func snapshotted(t *testing.T) (*sandbox, task.ID) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	tk, err := task.FindTask(st, "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	if snap, err := snapshot.Get(st, tk.ID.Qid()); err != nil || snap == nil {
		t.Fatalf("no snapshot after wisp snapshot: %v", err)
	}
	return s, tk.ID
}

func TestRemovingTheLastWorktreeDeletesTheSessionAndSnapshot(t *testing.T) {
	s, id := snapshotted(t)

	for _, name := range []string{"ENG-1/frontend", "ENG-1/backend"} {
		if out, err := s.wisp(s.home, "remove", name); err != nil {
			t.Fatalf("wisp remove %s: %v\n%s", name, err, out)
		}
	}
	st := s.store()
	defer st.Close()
	if got, err := session.Get(st, id.Qid()); err != nil || got.ID != "" {
		t.Errorf("the session is still recorded: %+v (%v)", got, err)
	}
	if snap, err := snapshot.Get(st, id.Qid()); err != nil || snap != nil {
		t.Errorf("the snapshot is still recorded: %+v (%v)", snap, err)
	}
}

func TestRemovingOneOfTwoWorktreesKeepsTheSession(t *testing.T) {
	s, id := snapshotted(t)

	if out, err := s.wisp(s.home, "remove", "ENG-1/frontend"); err != nil {
		t.Fatalf("wisp remove ENG-1/frontend: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	if got, err := session.Get(st, id.Qid()); err != nil || got.ID != id.Qid() || got.Name != "ENG-1" {
		t.Errorf("session = %+v (%v), want ENG-1's kept", got, err)
	}
	if snap, err := snapshot.Get(st, id.Qid()); err != nil || snap == nil {
		t.Errorf("the snapshot went (%v)", err)
	}
}

// oldLayoutSandbox has backend/feat in the old layout: a worktree under
// worktree_dir/<repo>/<name>, adopted by wisp import.
func oldLayoutSandbox(t *testing.T) *sandbox {
	s := newSandbox(t, "")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nworktree_dir = %q\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n",
		s.path("worktrees"), s.path("old")))
	s.repo("backend")
	s.run(s.path("src/backend"), "git", "worktree", "add", "-q", "-b", "feat", s.path("old/backend/feat"))
	if out, err := s.wisp(s.home, "import"); err != nil {
		t.Fatalf("wisp import: %v\n%s", err, out)
	}
	if !s.hasRecord(s.path("old/backend/feat")) {
		t.Fatal("wisp import didn't adopt old/backend/feat")
	}
	return s
}

// A record in the old layout still shows, but the commands that change
// things send you to wisp migrate.
func TestCommandsOnAnOldLayoutWorktreeSayMigrate(t *testing.T) {
	s := oldLayoutSandbox(t)
	wt := s.path("old/backend/feat")

	for _, args := range [][]string{
		{"remove", "backend/feat"},
		{"remove", "feat"},
		{"remove", "--force", "--task", "feat"},
		{"archive", "backend/feat"},
		{"resume", "--no-attach", "backend/feat"},
		{"setup", "backend/feat"},
		{"rename", "backend/feat", "other"},
	} {
		out, err := s.wisp(s.home, args...)
		if err == nil || !strings.Contains(out, "backend/feat is in the old layout: run wisp migrate first") {
			t.Errorf("wisp %s: err %v, want it sent to wisp migrate\n%s", strings.Join(args, " "), err, out)
		}
	}
	out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach")
	if err == nil || !strings.Contains(out, "run wisp migrate first") {
		t.Errorf("wisp add feat in backend: err %v, want it sent to wisp migrate\n%s", err, out)
	}

	if !s.hasRecord(wt) || !exists(wt) {
		t.Fatal("the old worktree or its record went")
	}
	if out, _ := s.wisp(s.home, "list", "--all"); !strings.Contains(out, "backend/feat") {
		t.Errorf("wisp list --all doesn't show it:\n%s", out)
	}
	if out, err := s.wisp(s.home, "info", "backend/feat"); err != nil || !strings.Contains(out, wt) {
		t.Errorf("wisp info backend/feat: %v\n%s", err, out)
	}
}

// wisp list loads the config twice on the run that imports old records
// and then adopts worktrees from worktree_dir; the warning still prints
// once.
func TestListWarnsAboutTheConfigOnce(t *testing.T) {
	s := newSandbox(t, fmt.Sprintf("worktree_dir = %q\n[repos.\"github.com/acme/app\".hooks]\nbefore-worktree-remove = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n", "~/old-worktrees"))
	s.write(".config/wisp/workspaces/old.json", `{"name":"old","repo":"/nowhere/app","repo_name":"app","worktree_path":"/nowhere/old-worktrees/app/old"}`)

	out, err := s.wisp(s.home, "list")
	if err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	if n := strings.Count(out, "wisp: config: before-worktree-remove is now teardown"); n != 1 {
		t.Errorf("the warning printed %d times, want once:\n%s", n, out)
	}
}
