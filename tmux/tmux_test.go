// tmux/tmux_test.go
package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentSessionOutsideTmux(t *testing.T) {
	orig := os.Getenv("TMUX")
	os.Unsetenv("TMUX")
	defer func() {
		if orig != "" {
			os.Setenv("TMUX", orig)
		}
	}()

	got := CurrentSession()
	if got != "" {
		t.Errorf("CurrentSession() = %q, want empty outside tmux", got)
	}
}

func TestSessionExistsNonexistent(t *testing.T) {
	privateServer(t)
	// A random session name should not exist
	if SessionExists("ws-test-nonexistent-session-12345") {
		t.Error("SessionExists() = true for nonexistent session")
	}
}

// privateServer points this package at a throwaway tmux server and kills
// it when the test ends, so tests never touch your real sessions.
func privateServer(t *testing.T) {
	t.Helper()
	sock := "ws-test-" + t.Name()
	t.Setenv("WISP_TMUX_SOCKET", sock)
	t.Cleanup(func() { command("kill-server").Run() })
}

func TestSessionOptionRoundTrip(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/x", t.TempDir()); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := SetSessionOption("backend/x", "@ws_session", "abcd2345"); err != nil {
		t.Fatalf("SetSessionOption: %v", err)
	}
	if got := SessionOption("backend/x", "@ws_session"); got != "abcd2345" {
		t.Errorf("SessionOption = %q, want abcd2345", got)
	}
}

func TestSessionOptionUnsetIsEmpty(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/y", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := SessionOption("backend/y", "@ws_session"); got != "" {
		t.Errorf("SessionOption = %q, want empty", got)
	}
}

func TestRunInWindowClosesWhenTheCommandExits(t *testing.T) {
	privateServer(t)
	dir := t.TempDir()
	if err := CreateSession("backend/w", dir); err != nil {
		t.Fatal(err)
	}
	marker := dir + "/ran"
	err := RunInWindow("backend/w", "setup", dir, "echo $WISP_PASSED > "+marker+"; sleep 0.3", map[string]string{"WISP_PASSED": "yes"})
	if err != nil {
		t.Fatalf("RunInWindow: %v", err)
	}
	if !WindowExists("backend/w", "setup") {
		t.Fatal("setup window missing while its command runs")
	}
	deadline := time.Now().Add(5 * time.Second)
	for WindowExists("backend/w", "setup") {
		if time.Now().After(deadline) {
			t.Fatal("setup window still open after its command exited")
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := os.ReadFile(marker)
	if strings.TrimSpace(string(got)) != "yes" {
		t.Errorf("window env: marker = %q, want yes", got)
	}
}

func TestWindowExistsIsFalseForAnotherName(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/v", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if WindowExists("backend/v", "setup") {
		t.Error("WindowExists = true for a window that was never made")
	}
}

func TestPaneInfoReadsThePaneAndSessionIds(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/p", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	SetSessionOption("backend/p", "@ws_session", "sess1234")
	panes, err := ListPanes()
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes = %+v, %v", panes, err)
	}
	p := panes[0]
	if p.ID == "" || p.PID == 0 || p.Window == "" || p.Session != "backend/p" || p.WsSession != "sess1234" || p.WsPane != "" {
		t.Errorf("listed pane = %+v", p)
	}
	if err := SetPaneOption(p.ID, "@ws_pane", "pane5678"); err != nil {
		t.Fatal(err)
	}
	got, err := PaneInfo(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WsPane != "pane5678" || got.WsSession != "sess1234" || got.ID != p.ID || got.Window != p.Window {
		t.Errorf("PaneInfo = %+v", got)
	}
	if got.Looking {
		t.Error("Looking = true with no client attached")
	}
}

func TestWindowOptionRoundTrip(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/o", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	panes, _ := ListPanes()
	w := panes[0].Window
	if err := SetWindowOption(w, "@ws_icon", "!"); err != nil {
		t.Fatal(err)
	}
	out, _ := command("show-options", "-wv", "-t", w, "@ws_icon").Output()
	if strings.TrimSpace(string(out)) != "!" {
		t.Errorf("@ws_icon = %q", out)
	}
	if err := SetWindowOption(w, "@ws_icon", ""); err != nil {
		t.Fatal(err)
	}
	out, _ = command("show-options", "-wv", "-t", w, "@ws_icon").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("@ws_icon after unset = %q", out)
	}
}

func TestClaimPaneOptionKeepsTheFirstValue(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/c", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	panes, _ := ListPanes()
	pane := panes[0].ID
	got := make(chan string, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			v, err := ClaimPaneOption(pane, "@ws_pane", fmt.Sprintf("id%d", i))
			if err != nil {
				t.Error(err)
			}
			got <- v
		}(i)
	}
	first := <-got
	for i := 1; i < 8; i++ {
		if v := <-got; v != first {
			t.Fatalf("claims disagree: %q and %q", first, v)
		}
	}
	if info, _ := PaneInfo(pane); info.WsPane != first {
		t.Errorf("@ws_pane = %q, want the claimed %q", info.WsPane, first)
	}
}

func TestSetupSessionSetsTheSessionEnvironment(t *testing.T) {
	privateServer(t)
	dir := t.TempDir()
	if err := SetupSession("backend/e", dir, []WindowConfig{{Name: "a"}, {Name: "b"}}, map[string]string{"WISP_NUMBER": "3"}, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := Output("show-environment", "-t", "backend/e", "WISP_NUMBER"); got != "WISP_NUMBER=3" {
		t.Errorf("session environment = %q, want WISP_NUMBER=3", got)
	}
}

// An agent's hook reads @ws_session as soon as the agent starts, so the
// session has it before any window's command runs.
func TestSetupSessionTagsTheSessionBeforeCommandsRun(t *testing.T) {
	privateServer(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "seen")
	read := fmt.Sprintf("tmux -L %s show-options -v -t backend/z @ws_session > %s", os.Getenv("WISP_TMUX_SOCKET"), out)
	if err := SetupSession("backend/z", dir, []WindowConfig{{Name: "a", Command: read}}, nil, "abcd2345"); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for i := 0; i < 50; i++ {
		if got, _ = os.ReadFile(out); len(got) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if strings.TrimSpace(string(got)) != "abcd2345" {
		t.Errorf("the window's command saw @ws_session = %q", got)
	}
}

// tmux matches a session name by prefix; ENG-1 isn't running because
// ENG-12 is.
func TestSessionExistsMatchesTheWholeName(t *testing.T) {
	privateServer(t)
	if err := CreateSession("ENG-12", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if SessionExists("ENG-1") {
		t.Error("ENG-1 exists because ENG-12 does")
	}
	if !SessionExists("ENG-12") {
		t.Error("ENG-12 doesn't exist")
	}
}

// A repo's folder name can hold a dot (next.js), which tmux reads as the
// window.pane separator in a target unless the session part ends with a colon.
func TestASessionNamedAfterARepoWithADotIsFound(t *testing.T) {
	privateServer(t)
	name := "next.js/feat"
	if err := SetupSession(name, t.TempDir(), []WindowConfig{{Name: "terminal"}, {Name: "server"}}, nil, "abcd2345"); err != nil {
		t.Fatalf("SetupSession: %v", err)
	}
	if !SessionExists(name) {
		t.Fatal("SessionExists is false for a running session")
	}
	if got := SessionOption(name, "@ws_session"); got != "abcd2345" {
		t.Errorf("@ws_session = %q, want abcd2345", got)
	}
	if !WindowExists(name, "server") {
		t.Error("WindowExists is false for its server window")
	}
	if err := RunInWindow(name, "setup", t.TempDir(), "sleep 5", nil); err != nil {
		t.Errorf("RunInWindow: %v", err)
	}
	if err := KillSession(name); err != nil {
		t.Fatalf("KillSession: %v", err)
	}
	if out, _ := Output("list-sessions", "-F", "#{session_name}"); strings.Contains(out, name) {
		t.Errorf("the session is still running: %q", out)
	}
}

// With base-index 1 in tmux.conf there is no window 0; a session is still
// set up with its windows named, its commands run and its first window
// current.
func TestSetupSessionWorksWithAnyBaseIndex(t *testing.T) {
	privateServer(t)
	if err := Run("new-session", "-d", "-s", "keep", ";", "set-option", "-g", "base-index", "1"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	windows := []WindowConfig{{Name: "a", Command: "touch " + mark}, {Name: "b"}}
	if err := SetupSession("backend/b", dir, windows, nil, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := Output("list-windows", "-t", "=backend/b", "-F", "#{window_name}"); got != "a\nb" {
		t.Errorf("windows = %q, want a and b", got)
	}
	if got, _ := Output("list-windows", "-t", "=backend/b", "-F", "#{window_name} #{window_active}"); got != "a 1\nb 0" {
		t.Errorf("windows and which is current = %q, want a current", got)
	}
	for i := 0; i < 50 && !fileExists(mark); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if !fileExists(mark) {
		t.Error("the first window's command didn't run")
	}
}

// tmux reads an argument starting with "-" as flags and one ending in ";"
// as the end of its command; commands like these are still typed whole,
// and Enter still pressed.
func TestSendLineTypesTheTextAsItIs(t *testing.T) {
	privateServer(t)
	got := filepath.Join(t.TempDir(), "got")
	pane, err := Output("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "typed", "cat > "+got)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{"make watch;", "-zsh", `echo a\;`, ";", "Enter"}
	for _, l := range lines {
		if err := SendLine(pane, l); err != nil {
			t.Fatal(err)
		}
	}
	want := strings.Join(lines, "\n") + "\n"
	var b []byte
	for i := 0; i < 50; i++ {
		if b, _ = os.ReadFile(got); string(b) == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("typed:\n%s\nwant:\n%s", b, want)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
