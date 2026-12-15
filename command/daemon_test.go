package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/tmux"
	"wisp/lib/testkit"
	"wisp/lib/wire"
)

// These tests give wisp daemon a HOME, an XDG_STATE_HOME and a fake
// launchctl of their own. Nothing loads a real launch agent.

type daemonFixture struct {
	home, state string
	paths       client.Paths
	plist       string
	self        string
	launchctl   *launchdtest.Fake
}

// newDaemonFixture sets HOME, XDG_STATE_HOME and the fake launchctl, gives
// the commands a wisp in the test's folder as self, and stubs daemonUp with up.
// launchctl print says the agent isn't loaded until the test answers otherwise.
func newDaemonFixture(t *testing.T, up func(context.Context, client.Paths) (wire.Version, error)) *daemonFixture {
	t.Helper()
	f := &daemonFixture{launchctl: launchdtest.NewFake(t), home: t.TempDir()}
	f.state, f.paths = testkit.DaemonState(t)
	f.plist = launchd.PlistPath(f.home)
	f.self = filepath.Join(t.TempDir(), "bin", "wisp")
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_STATE_HOME", f.state)
	t.Setenv("AI_AGENT", "")
	t.Setenv("WISP_TMUX_SOCKET", "")
	f.launchctl.Answer("print", "", 113)
	// With no WISP_TMUX_SOCKET, tmux would ask the developer's server, and
	// the parent check would find the Claude running the tests in one of
	// its panes: who calls is decided with no pane instead.
	oldPanes := listPanes
	listPanes = func() ([]tmux.Pane, error) { return nil, tmux.ErrNoServer }
	forgetActor()
	t.Cleanup(func() { listPanes = oldPanes; forgetActor() })

	oldUp := daemonUp
	t.Cleanup(func() { daemonUp = oldUp })
	if up != nil {
		daemonUp = up
	}
	return f
}

// serveVersion makes a wispd that answers every version request with v, on
// the fixture's socket, until the test ends. wisp daemon install reaches
// wispd over the socket, so its tests use this in place of daemonUp.
func (f *daemonFixture) serveVersion(t *testing.T, v wire.Version) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != wire.PathVersion {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set(wire.HeaderBuild, v.Build)
		_ = json.NewEncoder(w).Encode(v)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// thisBuild is a wispd of this wisp's build.
func thisBuild(pid int) wire.Version {
	return wire.Version{Build: wire.ThisBuild(), API: wire.API, MinAPI: wire.MinAPI, PID: pid}
}

// reach is client.DefaultReach with a wait of 200 ms, so a wispd that
// never answers fails a test quickly.
func (f *daemonFixture) reach() (client.Reach, error) {
	r, err := client.DefaultReach()
	r.Launcher.Self = f.self
	r.Wait = 200 * time.Millisecond
	return r, err
}

// serveRestartable makes a wispd of an old build, compatible with this
// wisp's API, that becomes this build when asked to restart. restarts counts
// the asks.
func (f *daemonFixture) serveRestartable(t *testing.T) (restarts *atomic.Int32) {
	t.Helper()
	restarts = new(atomic.Int32)
	var build atomic.Value
	build.Store("oldbuild")
	if err := os.MkdirAll(filepath.Dir(f.paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == wire.PathVersion:
			v := thisBuild(4242)
			v.Build = build.Load().(string)
			w.Header().Set(wire.HeaderBuild, v.Build)
			_ = json.NewEncoder(w).Encode(v)
		case r.Method == http.MethodPost && r.URL.Path == wire.PathRestart:
			restarts.Add(1)
			build.Store(wire.ThisBuild())
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte("{}\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return restarts
}

func answering(v wire.Version) func(context.Context, client.Paths) (wire.Version, error) {
	return func(context.Context, client.Paths) (wire.Version, error) { return v, nil }
}

func down(context.Context, client.Paths) (wire.Version, error) {
	return wire.Version{}, fmt.Errorf("%w (dial: no such file)", client.ErrDown)
}

// run runs wisp daemon args and returns its exit code, stdout and stderr.
func (f *daemonFixture) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := daemonMainWith(context.Background(), args, &stdout, &stderr, f.reach, f.self)
	return code, stdout.String(), stderr.String()
}

// verbs are the launchctl verbs the fake saw, in order.
func (f *daemonFixture) verbs() []string {
	var out []string
	for _, c := range f.launchctl.Calls() {
		out = append(out, c[0])
	}
	return out
}

// writeLog writes lines "line 01" to "line <n>" into wispd.log.
func (f *daemonFixture) writeLog(t *testing.T, n int) {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	if err := os.MkdirAll(filepath.Dir(f.paths.Log), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.paths.Log, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *daemonFixture) writePlist(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.plist, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// loaded makes launchctl print answer for a loaded agent running program.
func (f *daemonFixture) loaded(program string, pid int) {
	f.launchctl.Answer("print", loadedPrint(program, pid), 0)
}

// loadedPrint is launchctl print's output for a loaded agent running program.
func loadedPrint(program string, pid int) string {
	return fmt.Sprintf("gui/501/dev.wisp.daemon = {\n\tstate = running\n\tprogram = %s\n\tpid = %d\n\tlast exit code = (never exited)\n}\n", program, pid)
}

func TestDaemonInstallDryRunPrintsThePlistAndCommandsAndRunsNothing(t *testing.T) {
	f := newDaemonFixture(t, down)
	code, out, errOut := f.run(t, "install", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	uid := strconv.Itoa(os.Getuid())
	for _, want := range []string{
		"<string>" + f.self + "</string>",
		"<string>_daemon</string>",
		"launchctl bootout gui/" + uid + "/dev.wisp.daemon",
		"launchctl bootstrap gui/" + uid + " " + f.plist,
		f.plist,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(f.plist); !os.IsNotExist(err) {
		t.Errorf("the dry run wrote the plist: %v", err)
	}
	if _, err := os.Stat(f.paths.Dir); !os.IsNotExist(err) {
		t.Errorf("the dry run made the state folder: %v", err)
	}
	if calls := f.launchctl.Calls(); len(calls) != 0 {
		t.Errorf("the dry run ran launchctl: %q", calls)
	}
}

func TestDaemonInstallWritesThePlistAndBootstrapsIt(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveVersion(t, thisBuild(4242))
	code, out, errOut := f.run(t, "install")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	plist, err := os.ReadFile(f.plist)
	if err != nil {
		t.Fatal(err)
	}
	if want := "<key>ProgramArguments</key>\n\t<array>\n\t\t<string>" + f.self + "</string>\n\t\t<string>_daemon</string>\n\t</array>"; !strings.Contains(string(plist), want) {
		t.Errorf("plist lacks ProgramArguments %q:\n%s", want, plist)
	}
	if !strings.Contains(string(plist), "<string>"+f.paths.Log+"</string>") {
		t.Errorf("plist doesn't log to %s:\n%s", f.paths.Log, plist)
	}
	fi, err := os.Stat(filepath.Dir(f.paths.Log))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("logs/ is %v, want 0700", fi.Mode().Perm())
	}
	if got, want := f.verbs(), []string{"print", "bootstrap"}; !slices.Equal(got, want) {
		t.Errorf("launchctl calls = %q, want %q", got, want)
	}
	if want := "wisp: wispd is running build " + wire.ThisBuild() + " (pid 4242) on " + f.paths.Socket + "\n"; !strings.HasSuffix(out, want) {
		t.Errorf("output doesn't end with the daemon line:\n%s", out)
	}
}

func TestDaemonInstallReplacesALoadedAgent(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveVersion(t, thisBuild(4242))
	f.launchctl.Queue("print", loadedPrint("/old/wisp", 99), 0) // then not loaded, once booted out
	if code, _, errOut := f.run(t, "install"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	calls := f.launchctl.Calls()
	if got, want := f.verbs(), []string{"print", "bootout", "print", "bootstrap"}; !slices.Equal(got, want) {
		t.Fatalf("launchctl calls = %q, want %q", got, want)
	}
	if want := "gui/" + strconv.Itoa(os.Getuid()) + "/dev.wisp.daemon"; calls[1][1] != want {
		t.Errorf("bootout %q, want %q", calls[1][1], want)
	}
}

func TestDaemonInstallCarriesTheStateFolderPathAndTmuxSocket(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveVersion(t, thisBuild(4242))
	t.Setenv("WISP_TMUX_SOCKET", "wisp-test-sock")
	t.Setenv("TMUX_TMPDIR", "/tmux/tmpdir") // where the user's tmux keeps its sockets
	t.Setenv("CLAUDECODE", "1")             // alone it is still you
	// What wispd's notes and status check read from your terminal's
	// environment, as the hooks' did before them (F14).
	t.Setenv("CLAUDE_CONFIG_DIR", "/claude/config")
	t.Setenv("__CFBundleIdentifier", "com.example.terminal")
	t.Setenv("WISP_NOTIFIER", "log:/notes.log")
	t.Setenv("WISP_NOTIFIER_APP", "/Applications/notifier.app")
	check := func(name, plist string) {
		t.Helper()
		for _, want := range []string{
			"<key>PATH</key>\n\t\t<string>" + os.Getenv("PATH") + "</string>",
			"<key>XDG_STATE_HOME</key>\n\t\t<string>" + f.state + "</string>",
			"<key>WISP_TMUX_SOCKET</key>\n\t\t<string>wisp-test-sock</string>",
			"<key>TMUX_TMPDIR</key>\n\t\t<string>/tmux/tmpdir</string>",
			"<key>CLAUDE_CONFIG_DIR</key>\n\t\t<string>/claude/config</string>",
			"<key>__CFBundleIdentifier</key>\n\t\t<string>com.example.terminal</string>",
			"<key>WISP_NOTIFIER</key>\n\t\t<string>log:/notes.log</string>",
			"<key>WISP_NOTIFIER_APP</key>\n\t\t<string>/Applications/notifier.app</string>",
		} {
			if !strings.Contains(plist, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, plist)
			}
		}
		for _, leak := range []string{"WISP_AGENT", "wisp_agent_token", "AI_AGENT", "claude-code", "CLAUDECODE"} {
			if strings.Contains(plist, leak) {
				t.Errorf("%s carries %q:\n%s", name, leak, plist)
			}
		}
	}

	if code, _, errOut := f.run(t, "install"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	plist, err := os.ReadFile(f.plist)
	if err != nil {
		t.Fatal(err)
	}
	check("the plist", string(plist))

	// An agent's environment, with its token, which only a dry run accepts.
	actAsAgent(t)
	t.Setenv("WISP_AGENT", "wisp_agent_token")
	code, out, errOut := f.run(t, "install", "--dry-run")
	if code != 0 {
		t.Fatalf("dry run: exit %d: %s", code, errOut)
	}
	check("the dry run's plist", out)
}

// Only what is set goes in: without XDG_STATE_HOME, WISP_TMUX_SOCKET,
// TMUX_TMPDIR, CLAUDE_CONFIG_DIR, __CFBundleIdentifier, WISP_NOTIFIER or
// WISP_NOTIFIER_APP, the plist carries PATH alone.
func TestDaemonEnvLeavesOutWhatIsntSet(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin:/bin", "HOME": "/Users/me", "TMUX": "/private/tmp/tmux-501/default,1,0"}
	got := daemonEnv(func(k string) string { return env[k] })
	if want := map[string]string{"PATH": "/usr/bin:/bin"}; !maps.Equal(got, want) {
		t.Errorf("daemonEnv = %v, want %v", got, want)
	}
}

// The refusal's text is the policy's: daemon/install says what it is and
// why an agent can't.
func TestDaemonInstallRefusesAnAgentThroughThePolicy(t *testing.T) {
	f := newDaemonFixture(t, answering(wire.Version{Build: "abc123"}))
	actAsAgent(t)
	for _, verb := range []string{"install", "uninstall"} {
		code, _, errOut := f.run(t, verb)
		want := "wisp: agents can't install or remove wispd's launch agent: it changes what runs at the user's login; ask the user\n"
		if code != 1 || !strings.Contains(errOut, want) {
			t.Errorf("%s: exit %d, stderr %q; want 1 and %q", verb, code, errOut, want)
		}
	}
	if calls := f.launchctl.Calls(); len(calls) != 0 {
		t.Errorf("a refused agent ran launchctl: %q", calls)
	}
	if _, err := os.Stat(f.plist); !os.IsNotExist(err) {
		t.Errorf("a refused agent wrote the plist: %v", err)
	}
	if code, out, errOut := f.run(t, "install", "--dry-run"); code != 0 || !strings.Contains(out, "_daemon") {
		t.Errorf("dry run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestDaemonInstallShowsTheLogWhenTheDaemonDoesntAnswer(t *testing.T) {
	// install reaches wispd over the socket, where none listens: no daemonUp stub.
	f := newDaemonFixture(t, nil)
	f.writeLog(t, 25)
	code, _, errOut := f.run(t, "install")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut, "line 06\n") || !strings.Contains(errOut, "line 25\n") || strings.Contains(errOut, "line 05") {
		t.Errorf("stderr isn't the log's last 20 lines:\n%s", errOut)
	}
	if !strings.Contains(errOut, "not running") {
		t.Errorf("stderr doesn't say why:\n%s", errOut)
	}
}

func TestDaemonUninstallBootsOutAndRemovesThePlist(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.writePlist(t)
	f.loaded(f.self, 99)
	code, out, errOut := f.run(t, "uninstall")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got, want := f.verbs(), []string{"print", "bootout"}; !slices.Equal(got, want) {
		t.Errorf("launchctl calls = %q, want %q", got, want)
	}
	if _, err := os.Stat(f.plist); !os.IsNotExist(err) {
		t.Errorf("the plist is still there: %v", err)
	}
	if !strings.Contains(out, f.paths.Log) || !strings.Contains(out, f.paths.Spool) || !strings.Contains(out, "kept") {
		t.Errorf("output doesn't say the log and spool are kept:\n%s", out)
	}
}

func TestDaemonUninstallWithNothingInstalledIsFine(t *testing.T) {
	f := newDaemonFixture(t, nil)
	if code, _, errOut := f.run(t, "uninstall"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got, want := f.verbs(), []string{"print"}; !slices.Equal(got, want) {
		t.Errorf("launchctl calls = %q, want %q", got, want)
	}
}

// The daemon's uptime is read against daemonNow, so a slow run of the
// test still sees 90 seconds.
func TestDaemonStatusReportsAnAnsweringDaemon(t *testing.T) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	oldNow := daemonNow
	t.Cleanup(func() { daemonNow = oldNow })
	daemonNow = func() time.Time { return now }
	f := newDaemonFixture(t, answering(wire.Version{
		Build: wire.ThisBuild(), API: wire.API, MinAPI: wire.MinAPI, PID: 4242,
		Started: now.Add(-90 * time.Second),
	}))
	f.writePlist(t)
	f.loaded(f.self, 4242)
	code, out, errOut := f.run(t, "status")
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{f.plist, "running", "pid 4242", wire.ThisBuild(), "up 1m30s", f.paths.Socket} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "warning") {
		t.Errorf("status warns:\n%s", out)
	}
}

func TestDaemonStatusReportsADownDaemonWithTheLogTail(t *testing.T) {
	f := newDaemonFixture(t, down)
	f.writeLog(t, 15)
	code, out, _ := f.run(t, "status")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, want := range []string{"not installed", "not loaded", "not running", "line 06\n", "line 15\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line 05") {
		t.Errorf("status shows more than the log's last 10 lines:\n%s", out)
	}
}

func TestDaemonStatusCountsTheSpool(t *testing.T) {
	f := newDaemonFixture(t, answering(wire.Version{Build: wire.ThisBuild(), API: wire.API, MinAPI: wire.MinAPI}))
	for name, n := range map[string]int{"new": 3, "tmp": 1, "bad": 2} {
		dir := filepath.Join(f.paths.Spool, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("e%d.json", i)), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, out, _ := f.run(t, "status")
	if want := "spool:   3 waiting, 1 being written, 2 bad"; !strings.Contains(out, want) {
		t.Errorf("status lacks %q:\n%s", want, out)
	}
}

// Status only looks: it makes no spool folder and changes no mode.
func TestDaemonStatusLeavesTheSpoolAlone(t *testing.T) {
	f := newDaemonFixture(t, down)
	newDir := filepath.Join(f.paths.Spool, "new")
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.json", "b.json"} {
		if err := os.WriteFile(filepath.Join(newDir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, out, _ := f.run(t, "status")
	if want := "spool:   2 waiting, 0 being written, 0 bad"; !strings.Contains(out, want) {
		t.Errorf("status lacks %q:\n%s", want, out)
	}
	for _, name := range []string{"tmp", "bad"} {
		if _, err := os.Lstat(filepath.Join(f.paths.Spool, name)); !os.IsNotExist(err) {
			t.Errorf("status made spool/%s: %v", name, err)
		}
	}
	for _, dir := range []string{f.paths.Spool, newDir} {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("status changed %s's mode: %v %v", dir, fi.Mode().Perm(), err)
		}
	}
}

func TestDaemonStatusWarnsWhenLaunchdRunsAnotherProgram(t *testing.T) {
	f := newDaemonFixture(t, answering(wire.Version{Build: wire.ThisBuild(), API: wire.API, MinAPI: wire.MinAPI}))
	f.writePlist(t)
	f.loaded("/moved/away/wisp", 77)
	_, out, _ := f.run(t, "status")
	if !strings.Contains(out, "warning") || !strings.Contains(out, "/moved/away/wisp") || !strings.Contains(out, f.self) {
		t.Errorf("status doesn't warn about the moved program:\n%s", out)
	}
}

// skewed answers as a daemon of another build, with a *SkewError.
func skewed(api int) func(context.Context, client.Paths) (wire.Version, error) {
	return func(context.Context, client.Paths) (wire.Version, error) {
		v := wire.Version{Build: "oldbuild", API: api, MinAPI: api, PID: 4242, Started: time.Now().Add(-time.Minute)}
		return v, &client.SkewError{ClientBuild: wire.ThisBuild(), DaemonBuild: v.Build, ClientAPI: wire.API, DaemonMinAPI: v.MinAPI, DaemonAPI: v.API}
	}
}

func TestDaemonStatusReportsASkewedDaemon(t *testing.T) {
	t.Run("launchd runs this wisp", func(t *testing.T) {
		f := newDaemonFixture(t, skewed(wire.API))
		f.writePlist(t)
		f.loaded(f.self, 4242)
		code, out, errOut := f.run(t, "status")
		if code != 0 {
			t.Fatalf("exit %d: %s\n%s", code, errOut, out)
		}
		for _, want := range []string{"build oldbuild, pid 4242", "warning: wispd is build oldbuild, this wisp is build " + wire.ThisBuild(), "restarts on this wisp's build by itself within about 11 s"} {
			if !strings.Contains(out, want) {
				t.Errorf("status lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "install") || strings.Contains(out, "restart`") {
			t.Errorf("status advises a command when the daemon restarts by itself:\n%s", out)
		}
	})
	t.Run("launchd runs another wisp", func(t *testing.T) {
		f := newDaemonFixture(t, skewed(wire.API))
		f.writePlist(t)
		f.loaded("/old/wisp", 4242)
		_, out, _ := f.run(t, "status")
		want := "warning: wispd is build oldbuild, this wisp is build " + wire.ThisBuild() + "; launchd runs /old/wisp, not this wisp (" + f.self + "); wisp daemon install would point launchd at this wisp"
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
		if n := strings.Count(out, "warning"); n != 1 {
			t.Errorf("status warns %d times, want once:\n%s", n, out)
		}
	})
	t.Run("an API this wisp doesn't speak", func(t *testing.T) {
		f := newDaemonFixture(t, skewed(wire.API+1))
		f.loaded(f.self, 4242)
		_, out, _ := f.run(t, "status")
		if want := fmt.Sprintf("warning: wispd (build oldbuild) serves API %d to %d", wire.API+1, wire.API+1); !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	})
}

// launchd runs another wisp here (the fake isn't loaded), so a restart
// wouldn't bring this build: install says so rather than that wispd is down.
func TestDaemonInstallReportsAWispdItCantMakeThisBuild(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.serveVersion(t, wire.Version{Build: "oldbuild", API: wire.API + 1, MinAPI: wire.API + 1, PID: 4242})
	code, _, errOut := f.run(t, "install")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if strings.Contains(errOut, "didn't answer") || !strings.Contains(errOut, "serves API") {
		t.Errorf("install doesn't report the skew:\n%s", errOut)
	}
}

// launchd runs this wisp, so a wispd of another build that speaks this API is
// asked to restart, and install reports the new one.
func TestDaemonInstallRestartsAWispdOfAnotherBuildWhenLaunchdRunsThisWisp(t *testing.T) {
	f := newDaemonFixture(t, nil)
	restarts := f.serveRestartable(t)
	// Install's own look finds nothing loaded; after the bootstrap, launchd runs this wisp.
	f.launchctl.Queue("print", "", 113)
	f.launchctl.Answer("print", loadedPrint(f.self, 4242), 0)
	code, out, errOut := f.run(t, "install")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if restarts.Load() != 1 {
		t.Errorf("wispd was asked to restart %d times, want 1", restarts.Load())
	}
	if want := "wisp: wispd is running build " + wire.ThisBuild() + " (pid 4242)"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestDaemonStatusAgainstARealDaemon(t *testing.T) {
	testkit.Wisp(t) // before HOME moves: go build keeps its caches under HOME
	f := newDaemonFixture(t, nil)
	d := testkit.StartDaemon(t, testkit.WispdEnv(f.home, f.state))
	testkit.WaitHealthy(t, f.paths.Socket)

	code, out, errOut := f.run(t, "status")
	if code != 0 {
		t.Errorf("exit %d: %s\n%s", code, errOut, out)
	}
	if want := fmt.Sprintf("pid %d", d.Pid()); !strings.Contains(out, want) {
		t.Errorf("status lacks %q:\n%s", want, out)
	}
	// testkit.Wisp leaves VCS stamping out, so the daemon is this test
	// binary's build, devel, and status warns of no skew.
	if want := "wispd:   build " + wire.ThisBuild() + ", "; !strings.Contains(out, want) {
		t.Errorf("status lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "warning:") {
		t.Errorf("status warns of a skew:\n%s", out)
	}

	d.Signal(t, syscall.SIGTERM)
	if code := d.ExitCode(t); code != 0 {
		t.Errorf("wisp _daemon exit code = %d, want 0", code)
	}
}

func TestDaemonLogsPrintsTheLastLines(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.writeLog(t, 60)
	code, out, errOut := f.run(t, "logs")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.HasPrefix(out, "line 11\n") || !strings.HasSuffix(out, "line 60\n") {
		t.Errorf("logs isn't the last 50 lines:\n%s", out)
	}
	code, out, errOut = f.run(t, "logs", "-n", "3")
	if code != 0 {
		t.Fatalf("-n 3: exit %d: %s", code, errOut)
	}
	if want := "line 58\nline 59\nline 60\n"; out != want {
		t.Errorf("logs -n 3 = %q, want %q", out, want)
	}
}

func TestDaemonLogsFollowsUntilCancelled(t *testing.T) {
	f := newDaemonFixture(t, nil)
	f.writeLog(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &testkit.LockedBuffer{}
	done := make(chan int)
	go func() { done <- daemonMain(ctx, []string{"logs", "-f"}, out, &testkit.LockedBuffer{}) }()

	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(out.String(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("logs -f didn't print %q within 3 s:\n%s", want, out)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("line 02\n")
	log, err := os.OpenFile(f.paths.Log, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.WriteString("line 03\n"); err != nil {
		t.Fatal(err)
	}
	_ = log.Close()
	waitFor("line 03\n")

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("logs -f didn't stop after its context ended")
	}
	if got := out.String(); got != "line 01\nline 02\nline 03\n" {
		t.Errorf("output = %q", got)
	}
}
