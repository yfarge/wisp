// gateway/tmux/tmux_test.go
package tmux

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

func TestCurrentSessionOutsideTmux(t *testing.T) {
	orig := os.Getenv("TMUX")
	if err := os.Unsetenv("TMUX"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if orig != "" {
			if err := os.Setenv("TMUX", orig); err != nil {
				t.Fatal(err)
			}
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

// privateServer points this package at a throwaway tmux server, so tests
// never touch your real sessions. When the test ends it kills the server,
// then removes the socket file, which tmux leaves behind.
func privateServer(t *testing.T) {
	t.Helper()
	sock := "ws-test-" + t.Name()
	t.Setenv("WISP_TMUX_SOCKET", sock)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	socket := filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), sock)
	t.Cleanup(func() {
		_ = command("kill-server").Run() // the server may already be gone
		_ = os.Remove(socket)            // none when no server started
	})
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
	taskID, paneID := string(qidtest.ID[qid.Task](1)), string(qidtest.ID[qid.Pane](1))
	if err := SetSessionOption("backend/p", "@ws_session", taskID); err != nil {
		t.Fatal(err)
	}
	panes, err := ListPanes()
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes = %+v, %v", panes, err)
	}
	p := panes[0]
	if p.ID == "" || p.PID == 0 || p.Window == "" || p.Session != "backend/p" || p.WsSession != taskID || p.WsPane != "" {
		t.Errorf("listed pane = %+v", p)
	}
	// The server's socket, as $TMUX names it in the pane: pane ids repeat
	// across servers.
	if !filepath.IsAbs(p.Socket) || filepath.Base(p.Socket) != os.Getenv("WISP_TMUX_SOCKET") {
		t.Errorf("listed pane's socket = %q, want the private server's", p.Socket)
	}
	if err := SetPaneOption(p.ID, "@ws_pane", paneID); err != nil {
		t.Fatal(err)
	}
	got, err := PaneInfo(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WsPane != paneID || got.WsSession != taskID || got.ID != p.ID || got.Window != p.Window || got.Socket != p.Socket {
		t.Errorf("PaneInfo = %+v", got)
	}
	if got.Looking {
		t.Error("Looking = true with no client attached")
	}
	// ReadPane is the same read, in one call, without whether you look.
	if read, err := ReadPane(p.ID); err != nil || read != got {
		t.Errorf("ReadPane = %+v, %v; want %+v", read, err, got)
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

// tmux matches a session name by prefix; cache-tab isn't running because
// cache-table is.
func TestSessionExistsMatchesTheWholeName(t *testing.T) {
	privateServer(t)
	if err := CreateSession("cache-table", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if SessionExists("cache-tab") {
		t.Error("cache-tab exists because cache-table does")
	}
	if !SessionExists("cache-table") {
		t.Error("cache-table doesn't exist")
	}
}

// A repo's folder name can hold a dot (next.js), which tmux reads as the
// window.pane separator in a target unless the session part ends with a colon.
func TestASessionNamedAfterARepoWithADotIsFound(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("wisp runs on macOS; Ubuntu's tmux refuses this session name")
	}
	privateServer(t)
	name := "next.js/feat"
	if err := createSession(name, t.TempDir(), nil, "abcd2345"); err != nil {
		t.Fatalf("createSession: %v", err)
	}
	if err := run("new-window", "-d", "-t", SessionTarget(name), "-n", "server"); err != nil {
		t.Fatalf("new-window: %v", err)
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
	if out, _ := output("list-sessions", "-F", "#{session_name}"); strings.Contains(out, name) {
		t.Errorf("the session is still running: %q", out)
	}
}

// tmux reads an argument starting with "-" as flags and one ending in ";"
// as the end of its command; commands like these are still typed whole,
// and Enter still pressed.
func TestSendLineTypesTheTextAsItIs(t *testing.T) {
	privateServer(t)
	got := filepath.Join(t.TempDir(), "got")
	pane, err := output("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "typed", "cat > "+got)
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

func TestAttachUsesPrivateSocket(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "/x/y")
	got := attachArgv("a.b")
	want := []string{"tmux", "-L", "/x/y", "attach-session", "-t", "=a.b:"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("attachArgv = %q, want %q", got, want)
	}
}

// A new tmux server reads the user's tmux.conf. TestMain points HOME and
// XDG_CONFIG_HOME at a folder whose tmux.conf sets @wisp_test_conf, so a
// private server must report it. If it doesn't, the server read the real
// config, which runs wisp's hooks against the real state.
func TestPrivateServerReadsTheTestConfig(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/conf", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	out, err := command("show-options", "-gv", "@wisp_test_conf").Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != "1" {
		t.Errorf("@wisp_test_conf = %q, %v; want 1 (the server did not read the test tmux.conf)", got, err)
	}
}

// A session tagged before migration 16 holds its task's display id: the
// task's qid still finds it.
func TestSessionWithIDFindsATagFromBefore16(t *testing.T) {
	privateServer(t)
	if err := CreateSession("old", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionOption("old", "@ws_session", "aaaaaaab"); err != nil {
		t.Fatal(err)
	}
	if got := SessionWithID("qid::task:00000000-0000-7000-8000-000000000001"); got != "old" {
		t.Errorf("SessionWithID = %q, want old", got)
	}
	if got := SessionWithID("qid::task:00000000-0000-7000-8000-000000000002"); got != "" {
		t.Errorf("SessionWithID of another task = %q, want none", got)
	}
}

// With no tmux server, listing panes says so: no pane runs, which isn't
// the same as tmux failing.
func TestListPanesWithNoServerIsErrNoServer(t *testing.T) {
	privateServer(t) // nothing starts it
	if _, err := ListPanes(); !errors.Is(err, ErrNoServer) {
		t.Errorf("ListPanes with no server = %v, want ErrNoServer", err)
	}
}

// KillServer ends every session on the server; with no server, it says
// so. The test removes the socket tmux leaves, once the server is gone.
func TestKillServerEndsEverySession(t *testing.T) {
	privateServer(t)
	if err := CreateSession("a", t.TempDir()); err != nil {
		t.Fatalf("CreateSession a: %v", err)
	}
	if err := CreateSession("b", t.TempDir()); err != nil {
		t.Fatalf("CreateSession b: %v", err)
	}
	socket, err := DisplayMessage("a", "#{socket_path}")
	if err != nil {
		t.Fatal(err)
	}

	if err := KillServer(); err != nil {
		t.Fatalf("KillServer: %v", err)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removing the socket: %v", err)
	}
	if SessionExists("a") || SessionExists("b") {
		t.Error("a session outlived KillServer")
	}
	if err := KillServer(); !errors.Is(err, ErrNoServer) {
		t.Errorf("KillServer with no server = %v, want ErrNoServer", err)
	}
}

// ListAllWindows' error says which tmux call failed, and still wraps why.
func TestListAllWindowsErrorNamesTheCall(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := ListAllWindows("#{window_id}")
	if !errors.Is(err, exec.ErrNotFound) || !strings.HasPrefix(err.Error(), "tmux list-windows: ") {
		t.Errorf("ListAllWindows with no tmux binary = %v, want tmux list-windows: wrapping exec.ErrNotFound", err)
	}
}

// With no tmux binary, ListPanes's error says so: a caller can tell it
// from tmux running and failing.
func TestListPanesWithNoTmuxBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := ListPanes(); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("ListPanes with no tmux binary = %v, want exec.ErrNotFound", err)
	}
}

// KillServer refuses to run without WISP_TMUX_SOCKET, so it can never end
// the user's default server. PATH is emptied too, so no tmux could run.
func TestKillServerRefusesTheDefaultServer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("WISP_TMUX_SOCKET", "")
	err := KillServer()
	if err == nil || !strings.Contains(err.Error(), "WISP_TMUX_SOCKET") {
		t.Fatalf("KillServer() with no socket = %v, want a refusal naming WISP_TMUX_SOCKET", err)
	}
}

// Without a UTF-8 locale (launchd, env -i, a run-shell hook), a tmux client
// prints a format's tabs as _, and every -F read in wisp splits on tabs.
func TestFormatsKeepTabsWithoutAUTF8Locale(t *testing.T) {
	privateServer(t)
	if err := CreateSession("a", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	withoutALocale(t)
	out, err := ListAllWindows("#{session_name}\t#{window_name}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a\t") {
		t.Errorf("ListAllWindows = %q, want a tab after the session name", out)
	}
}

// withoutALocale unsets every variable that sets the locale, until the test
// ends.
func withoutALocale(t *testing.T) {
	t.Helper()
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		t.Setenv(k, "") // restores the value at the end
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

// FindSessionWithID tells "no session" from tmux failing: with no server
// running, no session has the tag and there is no error; when tmux fails
// otherwise, the error is given, never "".
func TestFindSessionWithIDGivesTmuxsError(t *testing.T) {
	privateServer(t) // nothing starts it
	if name, err := FindSessionWithID("qid::task:00000000-0000-7000-8000-000000000001"); name != "" || err != nil {
		t.Errorf("with no server, FindSessionWithID = %q, %v; want none and no error", name, err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho 'lost server' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	name, err := FindSessionWithID("qid::task:00000000-0000-7000-8000-000000000001")
	if name != "" || err == nil || !strings.Contains(err.Error(), "lost server") {
		t.Errorf("with tmux failing, FindSessionWithID = %q, %v; want its error", name, err)
	}
}

// noServer is each way tmux says no server answers: none was running
// (no socket, or nothing listening on it), or the server exited while
// the command ran, as it does when its last session is killed. Any other
// failure is the command's own, and so is an error that isn't tmux's
// exit.
func TestNoServerIsEachWayTmuxSaysNoServerAnswers(t *testing.T) {
	exit := func(stderr string) error { return &exec.ExitError{Stderr: []byte(stderr)} }
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"no server running", exit("no server running on /tmp/tmux-501/wisp-test\n"), true},
		{"error connecting", exit("error connecting to /tmp/tmux-501/wisp-test (No such file or directory)\n"), true},
		{"server exited", exit("server exited unexpectedly\n"), true},
		{"no such session", exit("can't find session: x\n"), false},
		{"exit with no stderr", exit(""), false},
		{"not tmux's exit", errors.New("server exited unexpectedly"), false},
		{"no error", nil, false},
	} {
		if got := noServer(c.err); got != c.want {
			t.Errorf("%s: noServer = %v, want %v", c.name, got, c.want)
		}
	}
}

// tmux runs without an agent's variables: a server it starts keeps the
// environment it started with and hands it to every window.
func TestTmuxRunsWithoutAnAgentsVariables(t *testing.T) {
	got := withoutAgent([]string{"PATH=/bin", "CLAUDECODE=1", "AI_AGENT=claude-code", "WISP_AGENT=wa1.x.y", "AI_AGENT_X=1"})
	if want := []string{"PATH=/bin", "AI_AGENT_X=1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("withoutAgent = %q, want %q", got, want)
	}
}

// A server started under an agent hands its variables to every window:
// KeepAgentOut says so, and stops the session's next windows getting them.
func TestKeepAgentOutRemovesEveryAgentVariable(t *testing.T) {
	privateServer(t)
	for _, name := range []string{"backend/c", "backend/k"} {
		if err := CreateSession(name, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	if had, err := KeepAgentOut("backend/c"); err != nil || had {
		t.Fatalf("KeepAgentOut on a clean server = %v, %v; want false", had, err)
	}
	for _, kv := range [][2]string{{"AI_AGENT", "claude-code"}, {"WISP_AGENT", "wa1.x.y"}} {
		if err := run("set-environment", "-g", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if had, err := KeepAgentOut("backend/k"); err != nil || !had {
		t.Fatalf("KeepAgentOut on a server with AI_AGENT = %v, %v; want true", had, err)
	}
	out, err := command("show-environment", "-t", SessionTarget("backend/k")).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CLAUDECODE", "AI_AGENT", "WISP_AGENT"} {
		if !strings.Contains(string(out), "-"+name+"\n") {
			t.Errorf("the session's environment doesn't remove %s:\n%s", name, out)
		}
	}
}
