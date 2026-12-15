package command

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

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

// wisp setup --wait, which a wait window runs before its command, waits
// on across a wispd restart: it says once that wispd isn't answering,
// tries again until one does, and ends once the setup succeeds, so the
// window's command still runs.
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
