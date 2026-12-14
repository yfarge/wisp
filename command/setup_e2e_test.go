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
)

// setupConfig writes setup as the sandbox's setup command, in the config
// wispd reads for each request, keeping the fixture's.
func (s *sandbox) setupConfig(setup string) {
	s.t.Helper()
	cfg, err := os.ReadFile(s.path(".config/wisp/config.toml"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(".config/wisp/config.toml", "setup = ["+setup+"]\n"+string(cfg))
}

// With wispd down when a setup run ends, the process that ran it tries to
// post the end, then spools it; wispd records it when it starts, as a
// hook's event. A failed run's end raises setup.failed then.
func TestSetupFinishedSpoolsWhenWispdIsDown(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")
	s.setupConfig(`"touch \"$HOME/started\"; while [ ! -e \"$HOME/go\" ]; do sleep 0.05; done; exit 3"`)

	// wisp setup with no session runs it here, as the window does, through
	// the same code.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.bin, "setup", "feat/backend")
	cmd.Dir = s.home
	cmd.Env = slices.Concat(s.env, forbidStoreFor([]string{"setup"}), []string{"WISP_TEST_SETUP_FINISH_RETRY=500ms"})
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	s.waitFor("the setup to start", func() bool { return exists(s.path("started")) })
	s.stopWispd()
	s.write("go", "")
	var exit *exec.ExitError
	if err := <-done; !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "wisp: setup failed for feat/backend (exit 3); log: ") {
		t.Fatalf("wisp setup = %v\n%s\nwant exit 1, saying the setup failed", err, stderr.String())
	}
	spooled := s.spooled()
	if len(spooled) != 1 || !strings.Contains(spooled[0], `"event":"setup-finished"`) || !strings.Contains(spooled[0], `"harness":"wisp"`) {
		t.Fatalf("spool/new = %q, want the run's end", spooled)
	}

	s.startWispd() // drains the spool before it serves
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
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.waitFor("the failed setup to need you", func() bool {
		out, _ := s.wisp(s.home, "info", "feat")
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
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=feat")
	s.setupConfig(`"false"`)
	_, stderr, code := s.wispSplit("wisp setup feat", s.home, nil, "", "setup", "feat")
	for _, r := range []string{"backend", "frontend"} {
		if !strings.Contains(stderr, "wisp: setup failed for feat/"+r+" (exit 1); log: ") {
			t.Errorf("stderr %q, want a line saying feat/%s's setup failed", stderr, r)
		}
	}
	if n := strings.Count(stderr, "wisp: "); n != 2 || code != 1 {
		t.Errorf("exit %d, stderr %q with %d wisp: lines; want 1 and 2", code, stderr, n)
	}
}
