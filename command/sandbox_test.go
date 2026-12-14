package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/shellquote"
	"wisp/lib/common/testenv"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite"
)

// These tests run the real wisp binary against a sandbox: a fake HOME, its
// own state folder and a private tmux server. They never touch your tmux,
// config, state or worktrees.

var (
	buildOnce sync.Once
	wispBin   string
	buildErr  error
	sockSeq   atomic.Int32
	agentRuns atomic.Int32 // numbers asAgentIn's runs
)

func TestMain(m *testing.M) {
	// The developer's shell may run under Claude Code, or in tmux. A test
	// that reads the actor would then act as an agent (AI_AGENT, a
	// WISP_AGENT token), and one that runs tmux in this process would ask
	// the developer's tmux server. WISP_TMUX_SOCKET names a socket in a
	// folder of its own, where no server runs, so no test reaches it, and
	// the Claude that runs the tests is under no pane. XDG_STATE_HOME
	// and WISP_STATE_DIR could name the developer's state folder, with its
	// wispd.sock and wisp.db. Tests that want any of these set them
	// themselves.
	testenv.UnsetShellVars()
	// A wispd that can't start waits 30 s before it exits; the test build
	// of wisp reads this instead, so tests of one don't wait.
	if err := os.Setenv("WISP_FAILED_START_WAIT", "0s"); err != nil {
		panic(err)
	}
	sockDir, err := os.MkdirTemp("", "wisp-no-tmux-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("WISP_TMUX_SOCKET", filepath.Join(sockDir, "tmux")); err != nil {
		panic(err)
	}
	// A command reaching wispd kicks launchd when none answers. A test that
	// didn't put launchdtest.Fake first on PATH finds this launchctl
	// instead of the real one: wispd isn't installed. A failing claude sits
	// beside it.
	noLaunchd := filepath.Join(sockDir, "bin")
	if err := os.MkdirAll(noLaunchd, 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(noLaunchd, "launchctl"), []byte("#!/bin/sh\nexit 113\n"), 0o755); err != nil {
		panic(err)
	}
	// Nor does any test, or a wispd it starts, find a real Claude: the
	// claude first on PATH fails. A sandbox puts its own before it.
	if err := os.WriteFile(filepath.Join(noLaunchd, "claude"), []byte("#!/bin/sh\necho 'claude: not in a test' >&2\nexit 1\n"), 0o755); err != nil {
		panic(err)
	}
	if err := os.Setenv("PATH", noLaunchd+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		panic(err)
	}
	code := testenv.Run(m)
	os.RemoveAll(sockDir)
	if wispBin != "" {
		os.RemoveAll(filepath.Dir(wispBin))
	}
	os.Exit(code)
}

func builtWisp(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wisp-bin-")
		if err != nil {
			buildErr = err
			return
		}
		// The path wisp's processes report (os.Executable resolves
		// /var to /private/var), so waitForDetached can find them.
		dir, _ = filepath.EvalSymlinks(dir)
		wispBin = filepath.Join(dir, "wisp")
		// The test build: WISP_FAIL_ACTIVITY's failpoints, and the
		// test/steps workflow with its _test-run command. Without VCS
		// stamping it reports build devel, as the test binary does, so the
		// two see no skew.
		out, err := exec.Command("go", "build", "-buildvcs=false", "-tags", "wisptest", "-o", wispBin, "wisp").CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return wispBin
}

type sandbox struct {
	t         *testing.T
	home      string
	sock      string
	bin       string
	env       []string
	launchctl *launchdtest.Fake // first on the sandbox's PATH; print says wispd isn't loaded
	wispd     *daemonProc       // started by the first s.wisp* call
	noDaemon  bool              // withoutDaemon: no s.wisp* call starts one
	// cliEnv is added to the environment of the wisp commands wispSplit
	// and start run, and not to the sandbox's wispd's: WISP_FORBID_STORE=1
	// shows a command never opened the store.
	cliEnv []string
	// setupRun and setupRunDisplay are the setup run an exit case's prep
	// names: $SETUP_RUN in its args is the run's qid, and its display id
	// prints as <display id>.
	setupRun, setupRunDisplay string
}

// newSandbox makes a fake HOME with a config whose only window is a shell,
// and starts a private tmux server with a session called keep. The first
// s.wisp* call starts the sandbox's own wispd, so a test may stage the
// store with sqlite.Open before then; withoutDaemon opts out. A fake
// launchctl is first on its PATH, and records the kicks.
func newSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	if testing.Short() {
		t.Skip("runs wisp, git and tmux")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	// A short home: tmux and git are happier with short paths.
	home, err := os.MkdirTemp("/tmp", "wisp-sb-")
	if err != nil {
		t.Fatal(err)
	}
	home, _ = filepath.EvalSymlinks(home)
	s := &sandbox{t: t, home: home, bin: builtWisp(t), sock: fmt.Sprintf("wisp-sb-%d-%d", os.Getpid(), sockSeq.Add(1))}
	// Before the environment is copied: NewFake puts it first on PATH.
	s.launchctl = launchdtest.NewFake(t)
	s.launchctl.Answer("print", "", 113)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		// AI_AGENT and CLAUDECODE too: the developer's shell may run under
		// Claude Code, and wisp would record the sandbox's commands as an
		// agent's (WISP_AGENT goes with WISP_*). CLAUDE_ENV_FILE, or a
		// recorded hook would write to the developer's Claude. And
		// CLAUDE_CONFIG_DIR, or install-hooks would write the real config.
		if name == "HOME" || name == "TMUX" || name == "TMUX_PANE" || name == "CLAUDECODE" || name == "AI_AGENT" || name == "CLAUDE_ENV_FILE" || name == "CLAUDE_CONFIG_DIR" || strings.HasPrefix(name, "WISP_") || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "GIT_") {
			continue
		}
		s.env = append(s.env, kv)
	}
	// bin/ comes first on PATH, with a claude that fails: no test reaches
	// a real Claude. A test that wants one replaces it (F5).
	for i, kv := range s.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			s.env[i] = "PATH=" + filepath.Join(home, "bin") + string(os.PathListSeparator) + path
		}
	}
	s.env = append(s.env,
		"HOME="+home,
		"XDG_STATE_HOME="+filepath.Join(home, "state"),
		"WISP_TMUX_SOCKET="+s.sock,
		"WISP_NOTIFIER=off",
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"SHELL=/bin/sh",
		// A hook waits this long for the sandbox's wispd, not 30 ms, which
		// a loaded machine misses; the tests of the miss path set it back
		// (realBudget). Only the test build reads it (F5).
		"WISP_TEST_HOOK_BUDGET="+sandboxHookBudget.String(),
	)
	s.noClaude()
	s.write(".gitconfig", "[user]\n\tname = t\n\temail = t@t\n[init]\n\tdefaultBranch = main\n")
	if config == "" {
		config = "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
	}
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "worktrees"))+config)
	s.run(home, "tmux", "-L", s.sock, "-f", "/dev/null", "new-session", "-d", "-s", "keep")
	socket := s.tmux("display-message", "-p", "#{socket_path}")
	t.Cleanup(func() {
		defer os.RemoveAll(home)
		// After waitForDetached: a _run or _purge still running finds its
		// wispd, as it would outside a test, where wispd outlives them.
		defer s.stopWispd()
		if err := exec.Command("tmux", "-L", s.sock, "kill-server").Run(); err != nil {
			t.Fatal(err)
		}
		os.Remove(socket) // tmux leaves it
		s.waitForDetached()
	})
	return s
}

// waitForDetached waits for the wisp processes a test left running
// (_purge, _run), which would write into
// the sandbox after it's gone. It never signals them: one still running
// after a while fails the test, naming its pid. Tests run one at a time,
// so every one running the binary is this test's. A wispd (wisp _daemon)
// isn't one: the sandbox stops its own after this, and a test stops any
// other it started when it ends.
func (s *sandbox) waitForDetached() {
	s.t.Helper()
	pattern := "^" + regexp.QuoteMeta(s.bin) + " "
	deadline := time.Now().Add(25 * time.Second) // past a paused run's limit, 20s
	for {
		out, _ := exec.Command("pgrep", "-f", pattern).Output() // none: pgrep exits 1
		daemons, _ := exec.Command("pgrep", "-f", pattern+"_daemon$").Output()
		pids := slices.DeleteFunc(strings.Fields(string(out)), func(pid string) bool {
			return slices.Contains(strings.Fields(string(daemons)), pid)
		})
		if len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			s.t.Errorf("wisp processes still running after the test, pids %s", strings.Join(pids, ", "))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *sandbox) write(rel, content string) {
	s.t.Helper()
	p := filepath.Join(s.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) path(rel string) string { return filepath.Join(s.home, rel) }

func (s *sandbox) run(dir, name string, args ...string) string {
	s.t.Helper()
	out, err := s.try(dir, name, args...)
	if err != nil {
		s.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

func (s *sandbox) try(dir, name string, args ...string) (string, error) {
	if name == "sqlite3" {
		// A wisp process in the sandbox (wispd, a hook) may be writing:
		// wait for it, as wisp's own connections do, instead of failing
		// with "database is locked".
		args = append([]string{"-cmd", ".timeout 5000"}, args...)
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = s.env
	if name == s.bin {
		cmd.Env = slices.Concat(s.env, forbidStoreFor(args))
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *sandbox) wisp(dir string, args ...string) (string, error) {
	s.startWispd()
	return s.try(dir, s.bin, args...)
}

// withoutDaemon keeps the sandbox's wispd from starting: its commands find
// none, and kick the fake launchctl.
func (s *sandbox) withoutDaemon() *sandbox {
	s.noDaemon = true
	return s
}

// startWispd starts the sandbox's wispd, once, unless withoutDaemon, and
// waits for it to answer. The sandbox's cleanup stops it, after
// waitForDetached.
func (s *sandbox) startWispd() {
	s.t.Helper()
	if s.wispd != nil || s.noDaemon {
		return
	}
	s.wispd = launchDaemon(s.t, s.daemonEnv()) // the sandbox's cleanup stops it
	waitHealthy(s.t, s.socket())
}

// sandboxHookBudget is how long a sandbox's hooks wait for its wispd.
const sandboxHookBudget = 10 * time.Second

// daemonEnv is the environment of the sandbox's wispd: the sandbox's,
// with notes written to notes.log, where the tests read them (s.notes),
// no chores on a timer behind the tests' backs (F5): a test runs one
// through its test route (s.chore), and setup windows whose wisp _setup
// may not open the store (WISP_TEST_WINDOW_FORBID_STORE).
func (s *sandbox) daemonEnv() []string {
	return slices.Concat(s.env, []string{"WISP_NOTIFIER=log:" + s.path("notes.log"), "WISP_TEST_CHORES=manual",
		"WISP_TEST_WINDOW_FORBID_STORE=1"})
}

// restartWispd stops the sandbox's wispd, if it runs, and starts another
// with env added to the sandbox's, which the sandbox's cleanup stops.
func (s *sandbox) restartWispd(env ...string) {
	s.t.Helper()
	s.stopWispd()
	s.wispd = launchDaemon(s.t, slices.Concat(s.daemonEnv(), env))
	waitHealthy(s.t, s.socket())
}

// stopWispd stops the sandbox's wispd, if it runs; the next s.wisp* call
// starts another.
func (s *sandbox) stopWispd() {
	s.t.Helper()
	if s.wispd != nil {
		s.wispd.stop(s.t)
		s.wispd = nil
	}
}

// wispdFailsToStart runs wisp _daemon once, as launchd does, with its
// stderr in logs/wispd.log, where a command's error shows its end, and
// fails the test unless it exits 1 before it serves. The sandbox then
// starts no wispd until the test sets noDaemon false.
func (s *sandbox) wispdFailsToStart() {
	s.t.Helper()
	s.stopWispd()
	s.noDaemon = true
	cmd := exec.Command(s.bin, "_daemon")
	cmd.Dir = s.home
	cmd.Env = s.daemonEnv()
	checkDaemonEnv(s.t, cmd.Env)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		s.t.Fatalf("wisp _daemon: %v, want exit 1\n%s", err, out)
	}
	s.write("state/wisp/logs/wispd.log", string(out))
}

// forbidStoreFor is what a wisp command with args runs with besides the
// sandbox's environment: WISP_FORBID_STORE=1 for the commands that run
// through wispd (wisp add, remove, archive, rename, migrate, resume and
// prune) and those that ask it (wisp about, done, title, setup, _setup,
// snapshot, import, explain and install-hooks), and tmux-init, which needs
// neither, so every test of one shows it never opened the store itself.
// wisp db restore restores with wispd down, through sqlite.Restore.
func forbidStoreFor(args []string) []string {
	if len(args) > 0 && slices.Contains([]string{"add", "remove", "archive", "rename", "migrate", "resume", "prune", "about", "done", "title", "setup", "_setup", "snapshot", "import", "explain", "install-hooks", "tmux-init"}, args[0]) {
		return []string{"WISP_FORBID_STORE=1"}
	}
	return nil
}

// socket is the sandbox's wispd's socket.
func (s *sandbox) socket() string { return s.path("state/wisp/wispd.sock") }

// wispSplitTimeout is how long wispSplit waits for one run of wisp.
const wispSplitTimeout = 30 * time.Second

// wispSplit runs wisp with env added to the sandbox's, stdin as given, and
// returns stdout and stderr apart, and the exit code (0 when it succeeded).
// Neither stream is trimmed. name labels a failure: a run still going after
// wispSplitTimeout is stopped, and fails the test with name, instead of
// hanging until go test's own limit.
func (s *sandbox) wispSplit(name, dir string, env []string, stdin string, args ...string) (stdout, stderr string, code int) {
	s.t.Helper()
	s.startWispd()
	ctx, cancel := context.WithTimeout(context.Background(), wispSplitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.bin, args...)
	// A process wisp started may hold its output open after wisp is
	// stopped: stop waiting for it too.
	cmd.WaitDelay = time.Second
	cmd.Dir = dir
	// exec uses the last of two values for one name, so env overrides.
	cmd.Env = slices.Concat(s.env, forbidStoreFor(args), s.cliEnv, env)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		s.t.Fatalf("%s: wisp %v still running after %s", name, args, wispSplitTimeout)
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		s.t.Fatalf("%s: wisp %v: %v", name, args, err)
	}
	return out.String(), errOut.String(), code
}

func (s *sandbox) tmux(args ...string) string {
	s.t.Helper()
	return s.run(s.home, "tmux", append([]string{"-L", s.sock}, args...)...)
}

// repo makes src/<name>, a clone of a bare origin with one commit on main.
func (s *sandbox) repo(name string) string {
	s.t.Helper()
	origin, clone := s.path("origin/"+name+".git"), s.path("src/"+name)
	s.run(s.home, "git", "init", "-q", "--bare", "-b", "main", origin)
	s.run(s.home, "git", "clone", "-q", origin, clone)
	s.run(clone, "git", "commit", "-q", "--allow-empty", "-m", "first")
	s.run(clone, "git", "push", "-q", "-u", "origin", "main")
	return clone
}

// attach attaches a client to the server, as a terminal would.
func (s *sandbox) attach(session string) {
	s.t.Helper()
	before := s.clientCount()
	// BSD script takes the command after the log file; util-linux's takes it
	// as one -c string.
	cmd := exec.Command("script", "-q", "/dev/null", "tmux", "-L", s.sock, "attach", "-t", "="+session)
	if runtime.GOOS == "linux" {
		cmd = exec.Command("script", "-qfc", "tmux -L "+s.sock+" attach -t ="+session, "/dev/null")
	}
	cmd.Env = append(append([]string{}, s.env...), "TERM=xterm-256color")
	// script copies stdin to the terminal and ends at its end, so it gets
	// a pipe nobody writes to.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }) // teardown: the process may be gone already
	s.waitFor("a client attached", func() bool { return s.clientCount() > before })
}

// clientCount is how many terminals are attached to the sandbox's tmux.
func (s *sandbox) clientCount() int {
	out, _ := s.try(s.home, "tmux", "-L", s.sock, "list-clients", "-F", "#{client_name}")
	return len(strings.Fields(out))
}

// pane is the pane of a session's window with this name.
func (s *sandbox) pane(session, window string) string {
	s.t.Helper()
	for _, line := range strings.Split(s.tmux("list-panes", "-s", "-t", "="+session, "-F", "#{window_name}\t#{pane_id}"), "\n") {
		if name, id, _ := strings.Cut(line, "\t"); name == window {
			return id
		}
	}
	s.t.Fatalf("no window %s in %s", window, session)
	return ""
}

// typeIn runs a command in a pane's shell, as you would at its prompt. A
// wisp command typed there finds the sandbox's wispd running.
func (s *sandbox) typeIn(pane, command string) {
	s.t.Helper()
	s.startWispd()
	s.tmux("send-keys", "-t", pane, "-l", command)
	s.tmux("send-keys", "-t", pane, "Enter")
}

// agentShell is a config whose agent window is a shell (sh stands in for
// the agent), so asAgentIn can type into it, and a shell window.
const agentShell = "[restore]\nallow = [\"sh\"]\n" +
	"[[windows]]\nname = \"agent\"\ncommand = \"sh\"\n" +
	"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"

// asAgentIn runs wisp args… as an agent in pane runs it: typed into the
// pane, which must be a shell, with agentEnv and then env's VAR=value
// pairs set for it, and no input. So it runs under the pane's own
// processes, in dir, or in the pane's folder when dir is "" (an agent
// window opens at its task's folder). It runs in the background. It waits
// for the command with tmux wait-for, and gives its output, cd's error
// included, and an error when it exits non-zero. When the wait times out
// it fails the test with what the pane shows.
func (s *sandbox) asAgentIn(pane, dir string, env []string, args ...string) (string, error) {
	s.t.Helper()
	return s.agentRun(pane, dir, env, false, args...)
}

// asAgentOutlivingItsPane is asAgentIn for a command that stops the pane
// it runs in, or its task's session: it runs deaf to the hangup a pane's
// end sends, so it still finishes.
func (s *sandbox) asAgentOutlivingItsPane(pane, dir string, env []string, args ...string) (string, error) {
	s.t.Helper()
	return s.agentRun(pane, dir, env, true, args...)
}

func (s *sandbox) agentRun(pane, dir string, env []string, nohup bool, args ...string) (string, error) {
	s.t.Helper()
	return s.agentStart(pane, dir, env, nohup, args...)()
}

// asAgentStarting is asAgentIn that doesn't wait: it gives the wait,
// for a command that ends only once the test has done something, such
// as start the next wispd.
func (s *sandbox) asAgentStarting(pane, dir string, env []string, args ...string) func() (string, error) {
	s.t.Helper()
	return s.agentStart(pane, dir, env, false, args...)
}

func (s *sandbox) agentStart(pane, dir string, env []string, nohup bool, args ...string) func() (string, error) {
	s.t.Helper()
	s.startWispd()
	words := slices.Concat([]string{"env", agentEnv}, forbidStoreFor(args))
	for _, w := range slices.Concat(env, []string{s.bin}, args) {
		words = append(words, shellquote.Quote(w))
	}
	command := strings.Join(words, " ")
	if dir != "" {
		command = "cd " + shellquote.Quote(dir) + " && " + command
	}
	return s.startTyped(pane, command, nohup, fmt.Sprint("wisp ", args))
}

// runTyped types command, a shell command line, into pane, to run in the
// background with no input, and waits for it as agentRun says. what names
// it in a failure. It doesn't start wispd: its callers do, when they want
// it.
func (s *sandbox) runTyped(pane, command string, nohup bool, what string) (string, error) {
	s.t.Helper()
	return s.startTyped(pane, command, nohup, what)()
}

// startTyped is runTyped that gives the wait rather than waiting.
func (s *sandbox) startTyped(pane, command string, nohup bool, what string) func() (string, error) {
	s.t.Helper()
	n := agentRuns.Add(1)
	outFile, codeFile := s.path(fmt.Sprintf("agent-%d.out", n)), s.path(fmt.Sprintf("agent-%d.code", n))
	channel := fmt.Sprintf("wisp-agent-%d", n)
	script := fmt.Sprintf("{ %s; } >%s 2>&1; echo $? >%s; tmux -L %s wait-for -S %s",
		command, shellquote.Quote(outFile), shellquote.Quote(codeFile), shellquote.Quote(s.sock), channel)
	run := "sh -c " + shellquote.Quote(script) + " </dev/null >/dev/null 2>&1 &"
	if nohup {
		run = "nohup " + run
	}
	s.tmux("send-keys", "-t", pane, "-l", run)
	s.tmux("send-keys", "-t", pane, "Enter")
	return func() (string, error) {
		s.t.Helper()
		return s.waitTyped(pane, channel, outFile, codeFile, what)
	}
}

func (s *sandbox) waitTyped(pane, channel, outFile, codeFile, what string) (string, error) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wait := exec.CommandContext(ctx, "tmux", "-L", s.sock, "wait-for", channel)
	wait.Env = s.env
	if err := wait.Run(); err != nil {
		// What the pane shows, and wisp's output so far, say why: the
		// shell's error, or the command still running.
		screen, cerr := s.try(s.home, "tmux", "-L", s.sock, "capture-pane", "-p", "-t", pane)
		if cerr != nil {
			screen = "(capturing the pane: " + cerr.Error() + ")"
		}
		out, _ := os.ReadFile(outFile) // none when it never started
		s.t.Fatalf("waiting for %s in %s: %v\nthe pane shows:\n%s\nits output so far:\n%s", what, pane, err, screen, out)
	}
	out, err := os.ReadFile(outFile)
	if err != nil {
		s.t.Fatal(err)
	}
	code, err := os.ReadFile(codeFile)
	if err != nil {
		s.t.Fatal(err)
	}
	if c := strings.TrimSpace(string(code)); c != "0" {
		return strings.TrimSpace(string(out)), fmt.Errorf("exit status %s", c)
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *sandbox) waitFor(what string, ok func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// hasRecord reports whether a task records a worktree at this path.
func (s *sandbox) hasRecord(path string) bool {
	s.t.Helper()
	out, err := s.wisp(s.home, "list", "--all", "--json")
	if err != nil {
		s.t.Fatalf("wisp list: %v\n%s", err, out)
	}
	var tasks []listTask
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		s.t.Fatalf("wisp list --json: %v\n%s", err, out)
	}
	for _, t := range tasks {
		for _, r := range t.Repos {
			if r.Path == path {
				return true
			}
		}
	}
	return false
}

func (s *sandbox) hasSession(name string) bool {
	// The colon keeps a dot in the name (next.js/feat) from reading as a pane.
	_, err := s.try(s.home, "tmux", "-L", s.sock, "has-session", "-t", "="+name+":")
	return err == nil
}

// sql runs a statement on the sandbox's database.
func (s *sandbox) sql(query string, args ...any) {
	s.t.Helper()
	st, err := sqlite.Open(filepath.Join(s.home, "state", "wisp", "wisp.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// A sandbox's commands never see the developer's Claude Code config
// folder, so install-hooks and trust can't write to it.
func TestSandboxDropsClaudeConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	s := newSandbox(t, "")
	for _, kv := range s.env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Errorf("the sandbox's environment has %s", kv)
		}
	}
}

// A sandbox's commands reach a wispd of its own, which it stops when the
// test ends.
func TestSandboxHasItsOwnWispd(t *testing.T) {
	var pid int
	// Registered before the sandbox's, so it runs after them.
	t.Cleanup(func() {
		if pid == 0 {
			return
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("the sandbox's wispd, pid %d, is still running after its cleanup (%v)", pid, err)
		}
	})
	s := newSandbox(t, "")
	if _, err := os.Stat(s.socket()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wispd started before any wisp command: %v", err)
	}
	if out, err := s.wisp(s.home, "list"); err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	if !client.New(s.socket()).Up(context.Background(), client.ProbeBudget) {
		t.Fatal("the sandbox's wispd doesn't answer")
	}
	pid = s.wispd.cmd.Process.Pid
	if n := s.launchctl.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}
