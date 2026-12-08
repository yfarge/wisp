package command

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"wisp/notify"
	"wisp/status"
)

// paneStatus is a wisp pane's status, read with wisp info's sibling: the
// database.
func (s *sandbox) paneStatus(tmuxPane string) string {
	s.t.Helper()
	out, err := s.try(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE(status, '') FROM panes WHERE tmux_pane = '"+tmuxPane+"'")
	if err != nil {
		s.t.Fatalf("sqlite3: %v\n%s", err, out)
	}
	return out
}

// The picker passes through other sessions on its way: a done pane there
// mustn't count as seen, since you never looked at it.
func TestADonePaneIsSeenOnlyWhenYouLookAtIt(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range []string{"l", "a"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
	}
	s.attach("backend/a")
	pane := s.pane("backend/l", "terminal")
	if out, err := s.wisp(s.home, "pane", "status", "done", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}

	// What the hook does once the picker passed through l to a.
	s.wisp(s.home, "pane", "seen", pane)
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("after passing through, status = %q, want done", got)
	}

	client := s.tmux("list-clients", "-F", "#{client_name}")
	s.tmux("switch-client", "-c", client, "-t", "=backend/l")
	s.wisp(s.home, "pane", "seen", pane)
	if got := s.paneStatus(pane); got != "idle" {
		t.Errorf("after looking, status = %q, want idle", got)
	}
}

func TestAFailedTurnGetsTheFailedFace(t *testing.T) {
	for reason, want := range map[string]string{
		status.ReasonFailed:                  notify.MoodFailed,
		status.ReasonFailed + ": rate_limit": notify.MoodFailed,
		status.ReasonSetupFailed:             notify.MoodFailed,
		"permission":                         notify.MoodNeedsYou,
	} {
		if got := noteMood(status.NeedsYou, reason); got != want {
			t.Errorf("noteMood(needs_you, %q) = %s, want %s", reason, got, want)
		}
	}
}

// Claude blocked on a sandbox request fires no hook: only the 5-second
// check sees it, and you should still hear about it.
func TestTheCheckNotifiesWhenAnAgentStartsNeedingYou(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("backend/feat", "terminal")
	// Something running in the pane, for Claude's process.
	s.typeIn(pane, "sleep 600 & echo $! > "+s.path("agent.pid"))
	s.waitFor("the agent process", func() bool { return exists(s.path("agent.pid")) })
	s.write("bin/claude", `#!/bin/sh
echo "[{\"pid\": $(cat `+s.path("agent.pid")+`), \"kind\": \"interactive\", \"status\": \"busy\", \"waitingFor\": \"sandbox request\"}]"
`)
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "UPDATE panes SET status_since = '2026-01-01T00:00:00Z'")

	log := s.path("notes.log")
	check := exec.Command(s.bin, "status-line")
	check.Dir = s.home
	check.Env = append(append([]string{}, s.env...), "PATH="+s.path("bin")+":"+os.Getenv("PATH"), "WISP_NOTIFIER=log:"+log)
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("wisp status-line: %v\n%s", err, out)
	}
	if got := s.paneStatus(pane); got != "needs_you" {
		t.Fatalf("status = %q, want needs_you", got)
	}
	s.waitFor("a notification", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "needs you")
	})
}
