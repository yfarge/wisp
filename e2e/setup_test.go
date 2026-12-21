package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/shellquote"
	"wisp/lib/testkit"
)

// setupConfig writes setup as the sandbox's setup command, in the config
// wispd reads for each request, keeping the fixture's.
func (s *sandbox) setupConfig(setup string) {
	s.T.Helper()
	cfg, err := os.ReadFile(s.Path(".config/wisp/config.toml"))
	if err != nil {
		s.T.Fatal(err)
	}
	s.Write(".config/wisp/config.toml", "setup = ["+setup+"]\n"+string(cfg))
}

// With wispd down when a setup run ends, the process that ran it tries to
// post the end, then spools it; wispd records it when it starts, as a
// hook's event. A failed run's end raises setup.failed then.
func TestSetupFinishedSpoolsWhenWispdIsDown(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.Tmux("kill-session", "-t", "=feat")
	s.setupConfig(`"touch \"$HOME/started\"; while [ ! -e \"$HOME/go\" ]; do sleep 0.05; done; exit 3"`)

	// wisp setup with no session runs it here, as the window does, through
	// the same code.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, "setup", "feat/backend")
	cmd.Dir = s.Home
	cmd.Env = slices.Concat(s.Env, testkit.ForbidStoreFor([]string{"setup"}), []string{"WISP_TEST_SETUP_FINISH_RETRY=500ms"})
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	s.WaitFor("the setup to start", func() bool { return testkit.Exists(s.Path("started")) })
	s.StopWispd()
	s.Write("go", "")
	var exit *exec.ExitError
	if err := <-done; !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "wisp: setup failed for feat/backend (exit 3); log: ") {
		t.Fatalf("wisp setup = %v\n%s\nwant exit 1, saying the setup failed", err, stderr.String())
	}
	spooled := s.spooled()
	if len(spooled) != 1 || !strings.Contains(spooled[0], `"event":"setup-finished"`) || !strings.Contains(spooled[0], `"harness":"wisp"`) {
		t.Fatalf("spool/new = %q, want the run's end", spooled)
	}

	s.StartWispd() // drains the spool before it serves
	st := s.store()
	defer st.Close()
	var code int
	if err := st.DB.QueryRow(`SELECT exit_code FROM setup_run WHERE finished_at IS NOT NULL ORDER BY seq DESC LIMIT 1`).Scan(&code); err != nil || code != 3 {
		t.Errorf("the run's recorded exit = %d, %v; want 3", code, err)
	}
	for _, typ := range []string{"setup_finished", "setup.failed"} {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM event WHERE type = ?`, typ).Scan(&n); err != nil || n != 1 {
			t.Errorf("%d %s events, %v; want the run's", n, typ, err)
		}
	}
	if n := len(s.spooled()); n != 0 {
		t.Errorf("spool/new holds %d envelopes after wispd started, want none", n)
	}
}

// A setup that fails never parks the add that started it (design call
// 4): the add completes, and the setup window needs you.
func TestASetupFailureDoesntParkTheAdd(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the failed setup to need you", func() bool {
		out, _ := s.Wisp(s.Home, "info", "feat")
		return strings.Contains(out, "setup needs you (setup failed) in %")
	})
	st := s.store()
	defer st.Close()
	var state string
	if err := st.DB.QueryRow(`SELECT state FROM workflow_run WHERE workflow = 'add' ORDER BY rowid DESC LIMIT 1`).Scan(&state); err != nil || state != "completed" {
		t.Errorf("the add's run is %q, %v; want completed", state, err)
	}
}

// With no session, wisp setup runs each worktree's setup here. It goes on
// past the first that fails, says why each failed, and then fails with
// nothing more to say.
func TestSetupRerunOfTwoFailuresSaysBothThenFailsQuietly(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.Tmux("kill-session", "-t", "=feat")
	s.setupConfig(`"false"`)
	_, stderr, code := s.WispSplit("wisp setup feat", s.Home, nil, "", "setup", "feat")
	for _, r := range []string{"backend", "frontend"} {
		if !strings.Contains(stderr, "wisp: setup failed for feat/"+r+" (exit 1); log: ") {
			t.Errorf("stderr %q, want a line saying feat/%s's setup failed", stderr, r)
		}
	}
	if n := strings.Count(stderr, "wisp: "); n != 2 || code != 1 {
		t.Errorf("exit %d, stderr %q with %d wisp: lines; want 1 and 2", code, stderr, n)
	}
}

// wisp setup --wait, which a wait window runs before its command (with
// --until-success), waits on across a wispd restart: it says once that
// wispd isn't answering, tries again until one does, and ends once the
// setup succeeds, so the window's command still runs.
func TestSetupWaitGoesOnAcrossAWispdRestart(t *testing.T) {
	s := newSandbox(t, "setup = [\"touch \\\"$HOME/started\\\"; while [ ! -e \\\"$HOME/go\\\" ]; do sleep 0.05; done\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the setup to start", func() bool { return testkit.Exists(s.Path("started")) })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, "setup", "--wait", "feat/backend")
	cmd.Dir = s.Home
	cmd.Env = slices.Concat(s.Env, testkit.ForbidStoreFor([]string{"setup"}))
	out, err := os.Create(s.Path("wait.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	said := func() string { b, _ := os.ReadFile(s.Path("wait.out")); return string(b) }
	s.WaitFor("the wait to say it waits", func() bool { return strings.Contains(said(), "wisp: waiting for setup to finish") })

	s.StopWispd()
	select {
	case err := <-done:
		t.Fatalf("wisp setup --wait ended with wispd down: %v\n%s", err, said())
	case <-time.After(2500 * time.Millisecond):
	}
	s.StartWispd()
	s.Write("go", "")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("wisp setup --wait = %v, want exit 0 once the setup succeeded\n%s", err, said())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("wisp setup --wait still waiting 30 s after the setup was let go\n%s", said())
	}
	if !strings.Contains(said(), "wisp: trying again until wispd answers") {
		t.Errorf("the wait didn't say it was trying again:\n%s", said())
	}
}

// A setup window whose start wispd refuses keeps saying why until you
// press q, as one whose wispd can't start does: the window would close
// with its message otherwise.
func TestARefusedStartKeepsTheSetupWindowOpen(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	backendRun := s.latestRun("feat", "backend")
	display := s.idOf(`SELECT display_id FROM setup_run WHERE id = ?`, backendRun)
	pane := s.Pane("feat", "frontend:terminal")
	s.TypeIn(pane, "env WISP_FORBID_STORE=1 "+shellquote.Quote(s.Bin)+" _setup "+backendRun+" feat/frontend; echo exit=$?")
	shows := func() string { return s.Tmux("capture-pane", "-p", "-t", pane) }
	s.WaitFor("the refusal and q close", func() bool {
		return strings.Contains(shows(), "wisp: setup run "+display+" isn't feat/frontend's") && strings.Contains(shows(), "q close")
	})
	if strings.Contains(shows(), "exit=0") || strings.Contains(shows(), "exit=1") { // the typed line shows exit=$?
		t.Fatalf("wisp _setup ended before q:\n%s", shows())
	}
	s.Tmux("send-keys", "-t", pane, "q")
	s.WaitFor("wisp _setup to exit 1 on q", func() bool { return strings.Contains(shows(), "exit=1") })
}

// With wispd down, a failed setup window's r and q still end readably: r
// says why it can't begin the next run and waits for q; q closes the
// window, its status left for wispd, and logs why it couldn't clear it.
func TestAFailedSetupWindowsKeysWithWispdDown(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	back, front := s.Pane("feat", "backend:setup"), s.Pane("feat", "frontend:setup")
	shows := func(pane string) string {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", pane)
		return out
	}
	for _, p := range []string{back, front} {
		s.WaitFor("the failed setup's keys", func() bool { return strings.Contains(shows(p), "r retry · q close") })
	}
	s.StopWispd()

	s.Tmux("send-keys", "-t", back, "r")
	s.WaitFor("r to say why and offer q", func() bool {
		after := shows(back)[strings.Index(shows(back), "r retry · q close"):]
		return strings.Contains(after, "wisp: ") && strings.Contains(after, "q close")
	})
	s.Tmux("send-keys", "-t", front, "q")
	s.WaitFor("q to close frontend's setup window", func() bool { _, open := s.windowsOf("feat")["frontend:setup"]; return !open })
	s.WaitFor("hook.log to say why the status stayed", func() bool {
		b, _ := os.ReadFile(s.Path("state/wisp/logs/hook.log"))
		return strings.Contains(string(b), "clearing the setup window's status: ")
	})
	s.Tmux("send-keys", "-t", back, "q")
	s.WaitFor("q to close backend's setup window", func() bool { _, open := s.windowsOf("feat")["backend:setup"]; return !open })
}

// With no session, wisp setup runs in the terminal. Meanwhile it shows as
// running, and a second wisp setup (the picker's s, say) doesn't start
// another run in the same worktree.
func TestSetupWithNoSessionRunsOnceAtATime(t *testing.T) {
	s := newSandbox(t, "setup = [\"sleep 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.Tmux("kill-session", "-t", "=feat")

	first := exec.Command(s.Bin, "setup", "feat/backend")
	first.Env = s.Env
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Wait() }() // it was killed; its exit status is irrelevant
	s.WaitFor("the first setup running", func() bool {
		out, _ := s.Wisp(s.Home, "info", "feat/backend")
		return strings.Contains(out, "running since")
	})
	out, err := s.Wisp(s.Home, "setup", "feat/backend")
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

// wisp setup <task> reruns every worktree's setup; <task>/<repo> one.
func TestSetupOfATaskRerunsEachWorktree(t *testing.T) {
	s := taskSandbox(t, "setup = [\"echo set up in $PWD; echo display id $WISP_TASK_DISPLAY_ID; echo task qid $WISP_TASK_QID\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Tmux("kill-session", "-t", "=cache-tab")

	out, err := s.Wisp(s.Home, "setup", "cache-tab")
	if err != nil {
		t.Fatalf("wisp setup cache-tab: %v\n%s", err, out)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if !strings.Contains(out, "set up in "+s.Path("worktrees/cache-tab/"+repo)) {
			t.Errorf("%s's setup didn't run:\n%s", repo, out)
		}
	}

	st := s.store()
	defer st.Close()
	var id, displayID string
	if err := st.DB.QueryRow(`SELECT id, display_id FROM task WHERE name = 'cache-tab'`).Scan(&id, &displayID); err != nil {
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

	out, err = s.Wisp(s.Home, "setup", "cache-tab/frontend")
	if err != nil {
		t.Fatalf("wisp setup cache-tab/frontend: %v\n%s", err, out)
	}
	if strings.Contains(out, "worktrees/cache-tab/backend") || !strings.Contains(out, "worktrees/cache-tab/frontend") {
		t.Errorf("wisp setup cache-tab/frontend ran other than frontend's:\n%s", out)
	}
}

// A setup window has no agent: a failing run's status is the run's. It
// needs you in wisp info and in the queue, and wisp explain shows the run's
// history.
func TestSetupStatusIsKeyedToTheRun(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the failed setup to need you", func() bool {
		out, _ := s.Wisp(s.Home, "info", "feat")
		return strings.Contains(out, "setup needs you (setup failed) in %")
	})

	db := s.Path("state/wisp/wisp.db")
	run := s.Run(s.Home, "sqlite3", db, "SELECT id FROM setup_run ORDER BY seq DESC LIMIT 1")
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COALESCE(agent_id, '-') || ' ' || setup_run_id || ' ' || status FROM status"); got != "- "+run+" needs_you" {
		t.Errorf("status rows = %q, want run %s's needs_you, with no agent", got, run)
	}
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COUNT(*) FROM agent"); got != "0" {
		t.Errorf("the setup window has %s agents, want none", got)
	}
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COUNT(*) FROM setup_run r JOIN pane p ON p.id = r.pane_id "+
		"WHERE r.id = '"+run+"' AND p.tmux_pane IS NOT NULL"); got != "1" {
		t.Errorf("run %s recorded %s live panes, want the setup window's", run, got)
	}
	if out, err := s.Wisp(s.Home, "status-line"); err != nil || !strings.Contains(out, "✗") || !strings.Contains(out, "feat") {
		t.Errorf("the queue = %q, %v; want feat needing you", out, err)
	}
	out, err := s.Wisp(s.Home, "explain", "feat")
	if err != nil || !strings.Contains(out, "setup): needs you (setup failed)") || !strings.Contains(out, "working → needs you (setup failed)") {
		t.Errorf("wisp explain feat = %v\n%s\nwant the setup window and its run's history", err, out)
	}
}

// Closing a failed setup window with q: the window says nothing more, its
// process exits 1, and the run's needs you goes.
func TestClosingAFailedSetupWindowExitsOneAndClearsItsStatus(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the failed setup to need you", func() bool {
		out, _ := s.Wisp(s.Home, "info", "feat")
		return strings.Contains(out, "setup needs you (setup failed) in %")
	})
	paneID := ""
	for _, line := range strings.Split(s.Tmux("list-panes", "-s", "-t", "=feat", "-F", "#{pane_id} #{window_name}"), "\n") {
		if id, name, _ := strings.Cut(line, " "); name == "backend:setup" {
			paneID = id
		}
	}
	if paneID == "" {
		t.Fatal("no backend:setup window")
	}
	// Keep the pane after its process exits, to read how it exited.
	s.Tmux("set-option", "-w", "-t", paneID, "remain-on-exit", "on")
	s.Tmux("send-keys", "-t", paneID, "q")
	var dead string
	s.WaitFor("the setup window's process to exit", func() bool {
		dead = s.Tmux("display-message", "-p", "-t", paneID, "#{pane_dead} #{pane_dead_status}")
		return strings.HasPrefix(dead, "1 ")
	})
	if dead != "1 1" {
		t.Errorf("pane_dead pane_dead_status = %q, want 1 1", dead)
	}
	screen := s.Tmux("capture-pane", "-p", "-t", paneID)
	_, after, found := strings.Cut(screen, "q close")
	if !found {
		t.Fatalf("the window never showed \"q close\":\n%s", screen)
	}
	if strings.Contains(after, "wisp:") {
		t.Errorf("the window said more after q:\n%s", screen)
	}
	db := s.Path("state/wisp/wisp.db")
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COUNT(*) FROM status WHERE status = 'needs_you'"); got != "0" {
		t.Errorf("%s needs_you statuses after q, want none", got)
	}
}

// A new tmux server reads the user's tmux.conf. TestMain points HOME and
// XDG_CONFIG_HOME at a folder whose tmux.conf sets @wisp_test_conf, so a
// private server started without -f must report it. If it doesn't, the
// server read the real config, which runs wisp's hooks against the real state.
func TestPrivateTmuxServerReadsTheTestConfig(t *testing.T) {
	testkit.SkipWithoutTmux(t)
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

// wisp setup --wait waits while setup runs, and fails once it fails,
// naming the failed setup and its log, so an agent waiting on it isn't
// held. A wait on a setup that failed already fails at once.
func TestSetupWaitFailsOnceSetupFails(t *testing.T) {
	s := newSandbox(t, "setup = [\"touch \\\"$HOME/started\\\"; while [ ! -e \\\"$HOME/go\\\" ]; do sleep 0.05; done; exit 3\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the setup to start", func() bool { return testkit.Exists(s.Path("started")) })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, "setup", "--wait", "feat/backend")
	cmd.Dir = s.Home
	cmd.Env = slices.Concat(s.Env, testkit.ForbidStoreFor([]string{"setup"}))
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("wisp setup --wait ended while setup ran: %v\n%s%s", err, stdout.String(), stderr.String())
	case <-time.After(1500 * time.Millisecond):
	}
	s.Write("go", "")
	var err error
	select {
	case err = <-done:
	case <-time.After(15 * time.Second):
		t.Fatalf("wisp setup --wait still waiting 15 s after the setup failed\n%s", stdout.String())
	}
	log := s.idOf(`SELECT log_path FROM setup_run WHERE id = ?`, s.latestRun("feat", "backend"))
	want := "wisp: setup of feat/backend failed; see " + log + "\n"
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || stderr.String() != want {
		t.Fatalf("wisp setup --wait = %v, stderr %q; want exit 1 and %q", err, stderr.String(), want)
	}

	start := time.Now()
	_, again, code := s.WispSplit("wisp setup --wait", s.Home, nil, "", "setup", "--wait", "feat/backend")
	if code != 1 || again != want || time.Since(start) > 5*time.Second {
		t.Errorf("wisp setup --wait on the failed setup: exit %d, stderr %q after %s; want 1 and %q at once", code, again, time.Since(start), want)
	}
}

// wisp setup on a failed setup whose window is still open reruns it in
// that window, as r there does: the window's process starts the next run,
// though the window was split and its pane is in copy mode. On a setup
// still running in its window, it refuses.
func TestSetupRerunsAFailedSetupInItsOpenWindow(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	s.setupConfig(`"test -e \"$HOME/fixed\" || exit 3; touch \"$HOME/started\"; while [ ! -e \"$HOME/go\" ]; do sleep 0.05; done"`)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:setup")
	shows := func() string {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", pane)
		return out
	}
	s.WaitFor("the failed setup's keys", func() bool { return strings.Contains(shows(), "r retry · q close") })
	failed := s.latestRun("feat", "backend")
	s.Write("fixed", "")
	s.Tmux("split-window", "-b", "-d", "-t", pane, "cat")
	s.Tmux("copy-mode", "-t", pane)

	out, err := s.Wisp(s.Home, "setup", "feat/backend")
	if err != nil || !strings.Contains(out, "wisp: setup started again in feat:backend:setup") {
		t.Fatalf("wisp setup feat/backend = %v\n%s\nwant it rerun in the open window", err, out)
	}
	s.WaitFor("the window to start the next run", func() bool { return testkit.Exists(s.Path("started")) })
	if next := s.latestRun("feat", "backend"); next == failed {
		t.Errorf("the latest run is still the failed %s", failed)
	}
	if info := s.info("feat/backend"); !strings.Contains(info, "running since") {
		t.Errorf("wisp info feat/backend after the rerun:\n%s\nwant setup running", info)
	}

	out, err = s.Wisp(s.Home, "setup", "feat/backend")
	if err == nil || !strings.Contains(out, "wisp: setup is running in feat:backend:setup") {
		t.Errorf("wisp setup on the running setup = %v\n%s\nwant it refused", err, out)
	}
	s.Write("go", "")
	s.WaitFor("the setup to succeed", func() bool { return strings.Contains(s.info("feat/backend"), "ok in") })
}

// A wait_for_setup window waits through a failed setup: its command
// starts once a rerun of setup succeeds.
func TestAWaitForSetupWindowStartsOnceARerunSucceeds(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"+
		"[[windows]]\nname = \"server\"\ncommand = \"touch \\\"$HOME/served\\\"\"\nwait_for_setup = true\n")
	s.NoClaude()
	s.Repo("backend")
	s.setupConfig(`"test -e \"$HOME/fixed\" || exit 3"`)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	setup, server := s.Pane("feat", "backend:setup"), s.Pane("feat", "backend:server")
	shows := func(pane string) string {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", pane)
		return out
	}
	s.WaitFor("the failed setup's keys", func() bool { return strings.Contains(shows(setup), "r retry · q close") })
	s.WaitFor("the server window to wait for a rerun", func() bool {
		return strings.Contains(shows(server), "wisp: setup failed; waiting for it to be rerun")
	})
	if testkit.Exists(s.Path("served")) {
		t.Fatal("the server window's command started after setup failed")
	}
	s.Write("fixed", "")
	s.Tmux("send-keys", "-t", setup, "r")
	s.WaitFor("the server window's command to start", func() bool { return testkit.Exists(s.Path("served")) })
}

// Two wisp setup at once on a failed setup whose window is open rerun it
// once: one presses r in the window, and the other, which waits for it,
// finds setup running and is refused.
func TestTwoSetupsAtOnceRerunAFailedSetupOnce(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	s.setupConfig(`"test -e \"$HOME/fixed\" || exit 3; while [ ! -e \"$HOME/go\" ]; do sleep 0.05; done; exit 4"`)
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:setup")
	s.WaitFor("the failed setup's keys", func() bool {
		out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", pane)
		return strings.Contains(out, "r retry · q close")
	})
	before := s.setupRunsOf("feat")
	s.Write("fixed", "")

	type result struct {
		out string
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			out, err := s.Try(s.Home, s.Bin, "setup", "feat/backend")
			results <- result{out, err}
		}()
	}
	var started, refused int
	for range 2 {
		r := <-results
		switch {
		case r.err == nil && strings.Contains(r.out, "wisp: setup started again in feat:backend:setup"):
			started++
		case r.err != nil && strings.Contains(r.out, "wisp: setup is running in feat:backend:setup"):
			refused++
		default:
			t.Errorf("wisp setup feat/backend = %v\n%s\nwant it rerun, or refused as running", r.err, r.out)
		}
	}
	if started != 1 || refused != 1 {
		t.Errorf("%d reruns and %d refusals, want one of each", started, refused)
	}
	// A second r queued in the window would begin another run once this
	// one fails: let it fail, and wait a moment to see.
	s.Write("go", "")
	time.Sleep(1500 * time.Millisecond)
	if got := s.setupRunsOf("feat"); got != before+1 {
		t.Errorf("feat has %d setup runs, want %d: one more than before", got, before+1)
	}
}

// wisp setup --wait on a setup that ended without finishing fails once it
// has stayed that way past a moment (WISP_TEST_SETUP_DIED_AFTER here),
// naming its log; --until-success waits on for a rerun.
func TestSetupWaitFailsOnASetupThatDied(t *testing.T) {
	s := newSandbox(t, "setup = [\"touch \\\"$HOME/started\\\"; while [ ! -e \\\"$HOME/go\\\" ]; do sleep 0.05; done\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the setup to start", func() bool { return testkit.Exists(s.Path("started")) })
	s.Tmux("kill-window", "-t", s.Pane("feat", "backend:setup"))
	s.WaitFor("the setup to have died", func() bool { return strings.Contains(s.info("feat/backend"), "ended without finishing") })
	log := s.idOf(`SELECT log_path FROM setup_run WHERE id = ?`, s.latestRun("feat", "backend"))

	env := []string{"WISP_TEST_SETUP_DIED_AFTER=2s"}
	start := time.Now()
	_, stderr, code := s.WispSplit("wisp setup --wait", s.Home, env, "", "setup", "--wait", "feat/backend")
	want := "wisp: setup of feat/backend ended without finishing; see " + log + "\n"
	if took := time.Since(start); code != 1 || stderr != want || took < 2*time.Second || took > 10*time.Second {
		t.Errorf("wisp setup --wait on the setup that died: exit %d, stderr %q after %s; want 1 and %q after 2 s", code, stderr, took, want)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, "setup", "--wait", "--until-success", "feat/backend")
	cmd.Dir = s.Home
	cmd.Env = slices.Concat(s.Env, testkit.ForbidStoreFor([]string{"setup"}), env)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Errorf("wisp setup --wait --until-success ended on the setup that died: %v", err)
	case <-time.After(4 * time.Second):
		cancel()
		if err := <-done; err == nil {
			t.Error("wisp setup --wait --until-success exited 0 on the setup that died")
		}
	}
}
