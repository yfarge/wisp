package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/shellquote"
	"wisp/lib/domain-orchestration/resume"
	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// A failing database's error says whose number was being read.
func TestTaskNumberSaysWhoseNumberItReads(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, err = resume.Number(st, task.ID("qid::task:00000000-0000-7000-8000-000000000001"), "feat")
	if err == nil || !strings.HasPrefix(err.Error(), "reading feat's port number: ") || errs.CodeOf(err) != errs.Internal {
		t.Errorf("taskNumber on a closed database = %v, want an internal error starting reading feat's port number: ", err)
	}
}

// The setup run resume.BeginSetup begins gives the task its number, the
// one ports keeps, and resume.SetupEnv passes it on as WISP_NUMBER.
func TestSetupStillGetsItsNumber(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := filepath.Join(t.TempDir(), "backend", "feat")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: dir}
	if err := recordAdd(st, w, filepath.Dir(dir), actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if n, err := ports.Number(st.DB, w.TaskID.Qid()); err != nil || n != 0 {
		t.Fatalf("number %d, %v before setup, want none", n, err)
	}
	id, err := resume.BeginSetup(st, w, func(what string, err error) {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := resume.Number(st, w.TaskID, w.SessionName())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("the task's number after its first setup run = %d, want 1", n)
	}
	if env := resume.SetupEnv("", w, n); env.Number != n {
		t.Errorf("SetupEnv's number = %d, want %d", env.Number, n)
	}
	// The log lands at logs/setup-<repo>--<name>-<time>-<id>.log.
	r, err := setupruns.Latest(st, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != id {
		t.Fatalf("latest run %v, want the one just begun (%v)", r.ID, id)
	}
	if dir := filepath.Dir(r.LogPath); dir != filepath.Join(filepath.Dir(st.Path), "logs") {
		t.Errorf("log in %s, want the logs folder beside the database", dir)
	}
	logName := regexp.MustCompile(`^setup-backend--feat-\d{8}-\d{6}-[a-z2-7]{8}\.log$`)
	if base := filepath.Base(r.LogPath); !logName.MatchString(base) {
		t.Errorf("log name %q doesn't match %s", base, logName)
	}
}

// With no session, wisp setup runs in the terminal. Meanwhile it shows as
// running, and a second wisp setup (the picker's s, say) doesn't start
// another run in the same worktree.
func TestSetupWithNoSessionRunsOnceAtATime(t *testing.T) {
	s := newSandbox(t, "setup = [\"sleep 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")

	first := exec.Command(s.bin, "setup", "feat/backend")
	first.Env = s.env
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Wait() }() // it was killed; its exit status is irrelevant
	s.waitFor("the first setup running", func() bool {
		out, _ := s.wisp(s.home, "info", "feat/backend")
		return strings.Contains(out, "running since")
	})
	out, err := s.wisp(s.home, "setup", "feat/backend")
	if err == nil || !strings.Contains(out, "already running") {
		t.Errorf("a second wisp setup: err %v, output %q; want it refused", err, out)
	}
}

// shellquote.Quote's words come back from sh as they were.
func TestShellQuoteSurvivesTheShell(t *testing.T) {
	for _, s := range []string{"plain", "with space", "it's", `a"b$c`, ""} {
		out, err := exec.Command("sh", "-c", "printf %s "+shellquote.Quote(s)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != s {
			t.Errorf("shellquote.Quote(%q) came back as %q", s, out)
		}
	}
}

func TestTmuxInitReplacesAPickerSessionNotRunningWispPick(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-pickinit")
	if err := exec.Command("tmux", "-L", "ws-test-pickinit", "-f", "/dev/null", "new-session", "-d", "-s", "_wisp", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-pickinit")
	replaceForeignPicker()
	if exec.Command("tmux", "-L", "ws-test-pickinit", "has-session", "-t", "=_wisp").Run() == nil {
		t.Error("a _wisp session running something else is still there")
	}
}

// tidyServer, once the private server labelled sock is running, reads its
// socket's path. When the test ends it kills the server, then removes the
// socket file, which tmux leaves behind.
func tidyServer(t *testing.T, sock string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", sock, "display-message", "-p", "#{socket_path}").Output()
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", sock, "kill-server").Run() // the server may be gone already
		if err == nil {
			_ = os.Remove(strings.TrimSpace(string(out)))
		}
	})
	if err != nil {
		t.Fatalf("reading the socket path of %s: %v", sock, err)
	}
}

// ws's picker, from before the rename, goes: prefix + s opens _wisp now.
func TestTmuxInitRemovesTheOldWsPicker(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-oldpicker")
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "keep", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-oldpicker")
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "_ws", "sleep 60 # ws pick --serve").Run(); err != nil {
		t.Fatal(err)
	}
	removeOldPicker()
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=_ws").Run() == nil {
		t.Error("the old _ws picker is still there")
	}
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=keep").Run() != nil {
		t.Error("removed another session")
	}
}

// wisp setup <task> reruns every worktree's setup; <task>/<repo> one.
func TestSetupOfATaskRerunsEachWorktree(t *testing.T) {
	s := taskSandbox(t, "setup = [\"echo set up in $PWD; echo display id $WISP_TASK_DISPLAY_ID; echo task qid $WISP_TASK_QID\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.tmux("kill-session", "-t", "=ENG-1")

	out, err := s.wisp(s.home, "setup", "ENG-1")
	if err != nil {
		t.Fatalf("wisp setup ENG-1: %v\n%s", err, out)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if !strings.Contains(out, "set up in "+s.path("worktrees/ENG-1/"+repo)) {
			t.Errorf("%s's setup didn't run:\n%s", repo, out)
		}
	}

	st := s.store()
	defer st.Close()
	var id, displayID string
	if err := st.DB.QueryRow(`SELECT id, display_id FROM task WHERE name = 'ENG-1'`).Scan(&id, &displayID); err != nil {
		t.Fatal(err)
	}
	if _, err := qid.ParseOf[qid.Task](id); err != nil {
		t.Errorf("the task row's id isn't a task qid: %v", err)
	}
	if !strings.Contains(out, "display id "+displayID+"\n") {
		t.Errorf("setup didn't see WISP_TASK_DISPLAY_ID=%s:\n%s", displayID, out)
	}
	if !strings.Contains(out, "task qid "+id+"\n") {
		t.Errorf("setup didn't see WISP_TASK_QID=%s:\n%s", id, out)
	}

	out, err = s.wisp(s.home, "setup", "ENG-1/frontend")
	if err != nil {
		t.Fatalf("wisp setup ENG-1/frontend: %v\n%s", err, out)
	}
	if strings.Contains(out, "worktrees/ENG-1/backend") || !strings.Contains(out, "worktrees/ENG-1/frontend") {
		t.Errorf("wisp setup ENG-1/frontend ran other than frontend's:\n%s", out)
	}
}

// A setup window has no agent: a failing run's status is the run's. It
// needs you in wisp info and in the queue, and wisp explain shows the run's
// history.
func TestSetupStatusIsKeyedToTheRun(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.waitFor("the failed setup to need you", func() bool {
		out, _ := s.wisp(s.home, "info", "feat")
		return strings.Contains(out, "setup needs you (setup failed) in %")
	})

	db := s.path("state/wisp/wisp.db")
	run := s.run(s.home, "sqlite3", db, "SELECT id FROM setup_run ORDER BY seq DESC LIMIT 1")
	if got := s.run(s.home, "sqlite3", db, "SELECT COALESCE(agent_id, '-') || ' ' || setup_run_id || ' ' || status FROM status"); got != "- "+run+" needs_you" {
		t.Errorf("status rows = %q, want run %s's needs_you, with no agent", got, run)
	}
	if got := s.run(s.home, "sqlite3", db, "SELECT COUNT(*) FROM agent"); got != "0" {
		t.Errorf("the setup window has %s agents, want none", got)
	}
	if got := s.run(s.home, "sqlite3", db, "SELECT COUNT(*) FROM setup_run r JOIN pane p ON p.id = r.pane_id "+
		"WHERE r.id = '"+run+"' AND p.tmux_pane IS NOT NULL"); got != "1" {
		t.Errorf("run %s recorded %s live panes, want the setup window's", run, got)
	}
	if out, err := s.wisp(s.home, "status-line"); err != nil || !strings.Contains(out, "✗") || !strings.Contains(out, "feat") {
		t.Errorf("the queue = %q, %v; want feat needing you", out, err)
	}
	out, err := s.wisp(s.home, "explain", "feat")
	if err != nil || !strings.Contains(out, "setup): needs you (setup failed)") || !strings.Contains(out, "working → needs you (setup failed)") {
		t.Errorf("wisp explain feat = %v\n%s\nwant the setup window and its run's history", err, out)
	}
}

// Closing a failed setup window with q: the window says nothing more, its
// process exits 1, and the run's needs you goes.
func TestClosingAFailedSetupWindowExitsOneAndClearsItsStatus(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.waitFor("the failed setup to need you", func() bool {
		out, _ := s.wisp(s.home, "info", "feat")
		return strings.Contains(out, "setup needs you (setup failed) in %")
	})
	paneID := ""
	for _, line := range strings.Split(s.tmux("list-panes", "-s", "-t", "=feat", "-F", "#{pane_id} #{window_name}"), "\n") {
		if id, name, _ := strings.Cut(line, " "); name == "backend:setup" {
			paneID = id
		}
	}
	if paneID == "" {
		t.Fatal("no backend:setup window")
	}
	// Keep the pane after its process exits, to read how it exited.
	s.tmux("set-option", "-w", "-t", paneID, "remain-on-exit", "on")
	s.tmux("send-keys", "-t", paneID, "q")
	var dead string
	s.waitFor("the setup window's process to exit", func() bool {
		dead = s.tmux("display-message", "-p", "-t", paneID, "#{pane_dead} #{pane_dead_status}")
		return strings.HasPrefix(dead, "1 ")
	})
	if dead != "1 1" {
		t.Errorf("pane_dead pane_dead_status = %q, want 1 1", dead)
	}
	screen := s.tmux("capture-pane", "-p", "-t", paneID)
	_, after, found := strings.Cut(screen, "q close")
	if !found {
		t.Fatalf("the window never showed \"q close\":\n%s", screen)
	}
	if strings.Contains(after, "wisp:") {
		t.Errorf("the window said more after q:\n%s", screen)
	}
	db := s.path("state/wisp/wisp.db")
	if got := s.run(s.home, "sqlite3", db, "SELECT COUNT(*) FROM status WHERE status = 'needs_you'"); got != "0" {
		t.Errorf("%s needs_you statuses after q, want none", got)
	}
}

// A new tmux server reads the user's tmux.conf. TestMain points HOME and
// XDG_CONFIG_HOME at a folder whose tmux.conf sets @wisp_test_conf, so a
// private server started without -f must report it. If it doesn't, the
// server read the real config, which runs wisp's hooks against the real state.
func TestPrivateTmuxServerReadsTheTestConfig(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	sock := fmt.Sprintf("ws-test-conf-%d", os.Getpid())
	t.Cleanup(func() {
		// tmux leaves the socket file when the server exits.
		socket, err := exec.Command("tmux", "-L", sock, "display-message", "-p", "#{socket_path}").Output()
		_ = exec.Command("tmux", "-L", sock, "kill-server").Run() // the server may be gone already
		if err == nil {
			_ = os.Remove(strings.TrimSpace(string(socket)))
		}
	})
	if err := exec.Command("tmux", "-L", sock, "new-session", "-d", "-s", "keep", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("tmux", "-L", sock, "show-options", "-gv", "@wisp_test_conf").Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != "1" {
		t.Errorf("@wisp_test_conf = %q, %v; want 1 (the server did not read the test tmux.conf)", got, err)
	}
}

// A wait whose wisp was replaced since it started (an upgrade) runs the
// new build in its place, rather than wait on a wispd it can't talk to.
func TestSetupWaitRunsTheNewBuildOnceReplaced(t *testing.T) {
	realReconnect, realExec := reconnect, execSelf
	t.Cleanup(func() { reconnect, execSelf = realReconnect, realExec })
	reconnect = func(context.Context) (*client.Client, error) {
		return nil, errs.New(errs.Internal, "%w", &client.StaleError{Skew: &client.SkewError{}, Replaced: true})
	}
	ran := errors.New("ran the new build")
	execSelf = func() error { return ran }
	if err := waitForSetup("feat/backend"); !errors.Is(err, ran) {
		t.Errorf("waitForSetup once replaced = %v, want the new build run", err)
	}
}
