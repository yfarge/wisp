package testkit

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
	"sync/atomic"
	"testing"
	"time"

	"wisp/lib/common/shellquote"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite"
)

var (
	sockSeq   atomic.Int32
	agentRuns atomic.Int32 // numbers AsAgentIn's runs
)

// AgentEnv is what makes a wisp an agent's in these tests: AI_AGENT, as
// Claude Code sets it in the commands it runs. CLAUDECODE alone is no
// agent (caller.Decide), and in tests the parent walk stops at the go
// test binary, so the Claude running the tests isn't counted.
const AgentEnv = "AI_AGENT=claude-code"

// Sandbox is what a test runs the real wisp binary against: a fake HOME,
// its own state folder, a private tmux server and a wispd of its own. It
// never touches your tmux, config, state or worktrees.
type Sandbox struct {
	T         *testing.T
	Home      string
	Sock      string // its tmux server's -L name
	Bin       string // the test build of wisp
	Env       []string
	Launchctl *launchdtest.Fake // first on the sandbox's PATH; print says wispd isn't loaded
	Wispd     *DaemonProc       // started by the first s.Wisp* call
	NoDaemon  bool              // WithoutDaemon: no s.Wisp* call starts one
	// CLIEnv is added to the environment of the wisp commands WispSplit
	// and start run, and not to the sandbox's wispd's: WISP_FORBID_STORE=1
	// shows a command never opened the store.
	CLIEnv []string
	// SetupRun and SetupRunDisplay are the setup run an exit case's prep
	// names: $SETUP_RUN in its args is the run's qid, and its display id
	// prints as <display id>.
	SetupRun, SetupRunDisplay string
}

// NewSandbox makes a fake HOME with a config whose only window is a shell,
// and starts a private tmux server with a session called keep. The first
// s.Wisp* call starts the sandbox's own wispd, so a test may stage the
// store with sqlite.Open before then; WithoutDaemon opts out. A fake
// launchctl is first on its PATH, and records the kicks.
func NewSandbox(t *testing.T, config string) *Sandbox {
	t.Helper()
	if testing.Short() {
		t.Skip("runs wisp, git and tmux")
	}
	SkipWithoutTmux(t)
	// A short home: tmux and git are happier with short paths.
	home, err := os.MkdirTemp("/tmp", "wisp-sb-")
	if err != nil {
		t.Fatal(err)
	}
	home, _ = filepath.EvalSymlinks(home)
	s := &Sandbox{T: t, Home: home, Bin: Wisp(t), Sock: fmt.Sprintf("wisp-sb-%d-%d", os.Getpid(), sockSeq.Add(1))}
	// Before the environment is copied: NewFake puts it first on PATH.
	s.Launchctl = launchdtest.NewFake(t)
	s.Launchctl.Answer("print", "", 113)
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
		s.Env = append(s.Env, kv)
	}
	// bin/ comes first on PATH, with a claude that fails: no test reaches
	// a real Claude. A test that wants one replaces it (F5).
	for i, kv := range s.Env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			s.Env[i] = "PATH=" + filepath.Join(home, "bin") + string(os.PathListSeparator) + path
		}
	}
	s.Env = append(s.Env,
		"HOME="+home,
		"XDG_STATE_HOME="+filepath.Join(home, "state"),
		"WISP_TMUX_SOCKET="+s.Sock,
		"WISP_NOTIFIER=off",
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"SHELL=/bin/sh",
		// A hook waits this long for the sandbox's wispd, not 30 ms, which
		// a loaded machine misses; the tests of the miss path set it back
		// (realBudget). Only the test build reads it (F5).
		"WISP_TEST_HOOK_BUDGET="+sandboxHookBudget.String(),
	)
	s.NoClaude()
	s.Write(".gitconfig", "[user]\n\tname = t\n\temail = t@t\n[init]\n\tdefaultBranch = main\n")
	if config == "" {
		config = "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"
	}
	s.Write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "worktrees"))+config)
	s.Run(home, "tmux", "-L", s.Sock, "-f", "/dev/null", "new-session", "-d", "-s", "keep")
	socket := s.Tmux("display-message", "-p", "#{socket_path}")
	t.Cleanup(func() {
		defer os.RemoveAll(home)
		// After WaitForDetached: a _run or _purge still running finds its
		// wispd, as it would outside a test, where wispd outlives them.
		defer s.StopWispd()
		if err := exec.Command("tmux", "-L", s.Sock, "kill-server").Run(); err != nil {
			t.Fatal(err)
		}
		os.Remove(socket) // tmux leaves it
		s.WaitForDetached()
	})
	return s
}

// WaitForDetached waits for the wisp processes a test left running
// (_purge, _run), which would write into the sandbox after it's gone. It never signals them: one still running
// after a while fails the test, naming its pid. Tests run one at a time,
// so every one running the binary is this test's. A wispd (wisp _daemon)
// isn't one: the sandbox stops its own after this, and a test stops any
// other it started when it ends.
func (s *Sandbox) WaitForDetached() {
	s.T.Helper()
	pattern := "^" + regexp.QuoteMeta(s.Bin) + " "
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
			s.T.Errorf("wisp processes still running after the test, pids %s", strings.Join(pids, ", "))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Write writes content to rel, under the sandbox's home, making its folders.
func (s *Sandbox) Write(rel, content string) {
	s.T.Helper()
	p := filepath.Join(s.Home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.T.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		s.T.Fatal(err)
	}
}

// Path is rel under the sandbox's home.
func (s *Sandbox) Path(rel string) string { return filepath.Join(s.Home, rel) }

// Run runs name in dir with the sandbox's environment, and fails the test
// when it fails. It gives the combined output, trimmed.
func (s *Sandbox) Run(dir, name string, args ...string) string {
	s.T.Helper()
	out, err := s.Try(dir, name, args...)
	if err != nil {
		s.T.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

// Try is Run that gives the error rather than failing the test.
func (s *Sandbox) Try(dir, name string, args ...string) (string, error) {
	if name == "sqlite3" {
		// A wisp process in the sandbox (wispd, a hook) may be writing:
		// wait for it, as wisp's own connections do, instead of failing
		// with "database is locked".
		args = append([]string{"-cmd", ".timeout 5000"}, args...)
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = s.Env
	if name == s.Bin {
		cmd.Env = slices.Concat(s.Env, ForbidStoreFor(args))
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Wisp runs the test build of wisp in dir, after starting the sandbox's
// wispd (StartWispd), and gives its combined output, trimmed.
func (s *Sandbox) Wisp(dir string, args ...string) (string, error) {
	s.StartWispd()
	return s.Try(dir, s.Bin, args...)
}

// WithoutDaemon keeps the sandbox's wispd from starting: its commands find
// none, and kick the fake launchctl.
func (s *Sandbox) WithoutDaemon() *Sandbox {
	s.NoDaemon = true
	return s
}

// StartWispd starts the sandbox's wispd, once, unless WithoutDaemon, and
// waits for it to answer. The sandbox's cleanup stops it, after
// WaitForDetached.
func (s *Sandbox) StartWispd() {
	s.T.Helper()
	if s.Wispd != nil || s.NoDaemon {
		return
	}
	s.Wispd = LaunchDaemon(s.T, s.DaemonEnv()) // the sandbox's cleanup stops it
	WaitHealthy(s.T, s.Socket())
}

// sandboxHookBudget is how long a sandbox's hooks wait for its wispd.
const sandboxHookBudget = 10 * time.Second

// DaemonEnv is the environment of the sandbox's wispd: the sandbox's,
// with notes written to notes.log, where the tests read them (s.notes),
// no chores on a timer behind the tests' backs (F5): a test runs one
// through its test route (s.chore), and setup windows whose wisp _setup
// may not open the store (WISP_TEST_WINDOW_FORBID_STORE).
func (s *Sandbox) DaemonEnv() []string {
	return slices.Concat(s.Env, []string{"WISP_NOTIFIER=log:" + s.Path("notes.log"), "WISP_TEST_CHORES=manual",
		"WISP_TEST_WINDOW_FORBID_STORE=1"})
}

// RestartWispd stops the sandbox's wispd, if it runs, and starts another
// with env added to the sandbox's, which the sandbox's cleanup stops.
func (s *Sandbox) RestartWispd(env ...string) {
	s.T.Helper()
	s.StopWispd()
	s.Wispd = LaunchDaemon(s.T, slices.Concat(s.DaemonEnv(), env))
	WaitHealthy(s.T, s.Socket())
}

// StopWispd stops the sandbox's wispd, if it runs; the next s.Wisp* call
// starts another.
func (s *Sandbox) StopWispd() {
	s.T.Helper()
	if s.Wispd != nil {
		s.Wispd.Stop(s.T)
		s.Wispd = nil
	}
}

// WispdFailsToStart runs wisp _daemon once, as launchd does, with its
// stderr in logs/wispd.log, where a command's error shows its end, and
// fails the test unless it exits 1 before it serves. The sandbox then
// starts no wispd until the test sets NoDaemon false.
func (s *Sandbox) WispdFailsToStart() {
	s.T.Helper()
	s.StopWispd()
	s.NoDaemon = true
	cmd := exec.Command(s.Bin, "_daemon")
	cmd.Dir = s.Home
	cmd.Env = s.DaemonEnv()
	CheckDaemonEnv(s.T, cmd.Env)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		s.T.Fatalf("wisp _daemon: %v, want exit 1\n%s", err, out)
	}
	s.Write("state/wisp/logs/wispd.log", string(out))
}

// ForbidStoreFor is what a wisp command with args runs with besides the
// sandbox's environment: WISP_FORBID_STORE=1 for the commands that run
// through wispd (wisp add, remove, archive, rename, migrate, resume and
// prune) and those that ask it (wisp about, done, title, setup, _setup,
// snapshot, import, explain and install-hooks), and tmux-init, which needs
// neither, so every test of one shows it never opened the store itself.
// wisp db restore restores with wispd down, through sqlite.Restore.
func ForbidStoreFor(args []string) []string {
	if len(args) > 0 && slices.Contains([]string{"add", "remove", "archive", "rename", "migrate", "resume", "prune", "about", "done", "title", "setup", "_setup", "snapshot", "import", "explain", "install-hooks", "tmux-init"}, args[0]) {
		return []string{"WISP_FORBID_STORE=1"}
	}
	return nil
}

// Socket is the sandbox's wispd's socket.
func (s *Sandbox) Socket() string { return s.Path("state/wisp/wispd.sock") }

// wispSplitTimeout is how long WispSplit waits for one run of wisp.
const wispSplitTimeout = 30 * time.Second

// WispSplit runs wisp with env added to the sandbox's, stdin as given, and
// returns stdout and stderr apart, and the exit code (0 when it succeeded).
// Neither stream is trimmed. name labels a failure: a run still going after
// wispSplitTimeout is stopped, and fails the test with name, instead of
// hanging until go test's own limit.
func (s *Sandbox) WispSplit(name, dir string, env []string, stdin string, args ...string) (stdout, stderr string, code int) {
	s.T.Helper()
	s.StartWispd()
	ctx, cancel := context.WithTimeout(context.Background(), wispSplitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, args...)
	// A process wisp started may hold its output open after wisp is
	// stopped: stop waiting for it too.
	cmd.WaitDelay = time.Second
	cmd.Dir = dir
	// exec uses the last of two values for one name, so env overrides.
	cmd.Env = slices.Concat(s.Env, ForbidStoreFor(args), s.CLIEnv, env)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		s.T.Fatalf("%s: wisp %v still running after %s", name, args, wispSplitTimeout)
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		s.T.Fatalf("%s: wisp %v: %v", name, args, err)
	}
	return out.String(), errOut.String(), code
}

// Tmux runs tmux on the sandbox's server, and fails the test when it fails.
func (s *Sandbox) Tmux(args ...string) string {
	s.T.Helper()
	return s.Run(s.Home, "tmux", append([]string{"-L", s.Sock}, args...)...)
}

// Repo makes src/<name>, a clone of a bare origin with one commit on main.
func (s *Sandbox) Repo(name string) string {
	s.T.Helper()
	origin, clone := s.Path("origin/"+name+".git"), s.Path("src/"+name)
	s.Run(s.Home, "git", "init", "-q", "--bare", "-b", "main", origin)
	s.Run(s.Home, "git", "clone", "-q", origin, clone)
	s.Run(clone, "git", "commit", "-q", "--allow-empty", "-m", "first")
	s.Run(clone, "git", "push", "-q", "-u", "origin", "main")
	return clone
}

// Attach attaches a client to the server, as a terminal would.
func (s *Sandbox) Attach(session string) {
	s.T.Helper()
	before := s.ClientCount()
	// BSD script takes the command after the log file; util-linux's takes it
	// as one -c string.
	cmd := exec.Command("script", "-q", "/dev/null", "tmux", "-L", s.Sock, "attach", "-t", "="+session)
	if runtime.GOOS == "linux" {
		cmd = exec.Command("script", "-qfc", "tmux -L "+s.Sock+" attach -t ="+session, "/dev/null")
	}
	cmd.Env = append(append([]string{}, s.Env...), "TERM=xterm-256color")
	// script copies stdin to the terminal and ends at its end, so it gets
	// a pipe nobody writes to.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.T.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.T.Fatal(err)
	}
	s.T.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }) // teardown: the process may be gone already
	s.WaitFor("a client attached", func() bool { return s.ClientCount() > before })
}

// ClientCount is how many terminals are attached to the sandbox's tmux.
func (s *Sandbox) ClientCount() int {
	out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "list-clients", "-F", "#{client_name}")
	return len(strings.Fields(out))
}

// Pane is the pane of a session's window with this name.
func (s *Sandbox) Pane(session, window string) string {
	s.T.Helper()
	for _, line := range strings.Split(s.Tmux("list-panes", "-s", "-t", "="+session, "-F", "#{window_name}\t#{pane_id}"), "\n") {
		if name, id, _ := strings.Cut(line, "\t"); name == window {
			return id
		}
	}
	s.T.Fatalf("no window %s in %s", window, session)
	return ""
}

// TypeIn runs a command in a pane's shell, as you would at its prompt. A
// wisp command typed there finds the sandbox's wispd running.
func (s *Sandbox) TypeIn(pane, command string) {
	s.T.Helper()
	s.StartWispd()
	s.Tmux("send-keys", "-t", pane, "-l", command)
	s.Tmux("send-keys", "-t", pane, "Enter")
}

// AgentShell is a config whose agent window is a shell (sh stands in for
// the agent), so AsAgentIn can type into it, and a shell window.
const AgentShell = "[restore]\nallow = [\"sh\"]\n" +
	"[[windows]]\nname = \"agent\"\ncommand = \"sh\"\n" +
	"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"

// AsAgentIn runs wisp args… as an agent in pane runs it: typed into the
// pane, which must be a shell, with AgentEnv and then env's VAR=value
// pairs set for it, and no input. So it runs under the pane's own
// processes, in dir, or in the pane's folder when dir is "" (an agent
// window opens at its task's folder). It runs in the background. It waits
// for the command with tmux wait-for, and gives its output, cd's error
// included, and an error when it exits non-zero. When the wait times out
// it fails the test with what the pane shows.
func (s *Sandbox) AsAgentIn(pane, dir string, env []string, args ...string) (string, error) {
	s.T.Helper()
	return s.agentRun(pane, dir, env, false, args...)
}

// AsAgentOutlivingItsPane is AsAgentIn for a command that stops the pane
// it runs in, or its task's session: it runs deaf to the hangup a pane's
// end sends, so it still finishes.
func (s *Sandbox) AsAgentOutlivingItsPane(pane, dir string, env []string, args ...string) (string, error) {
	s.T.Helper()
	return s.agentRun(pane, dir, env, true, args...)
}

func (s *Sandbox) agentRun(pane, dir string, env []string, nohup bool, args ...string) (string, error) {
	s.T.Helper()
	return s.agentStart(pane, dir, env, nohup, args...)()
}

// AsAgentStarting is AsAgentIn that doesn't wait: it gives the wait,
// for a command that ends only once the test has done something, such
// as start the next wispd.
func (s *Sandbox) AsAgentStarting(pane, dir string, env []string, args ...string) func() (string, error) {
	s.T.Helper()
	return s.agentStart(pane, dir, env, false, args...)
}

func (s *Sandbox) agentStart(pane, dir string, env []string, nohup bool, args ...string) func() (string, error) {
	s.T.Helper()
	s.StartWispd()
	words := slices.Concat([]string{"env", AgentEnv}, ForbidStoreFor(args))
	// The pane's login shell can put the system's folders first on PATH
	// (macOS's path_helper does), and with them the real launchctl.
	for _, kv := range s.Env {
		if strings.HasPrefix(kv, "PATH=") {
			words = append(words, shellquote.Quote(kv))
		}
	}
	for _, w := range slices.Concat(env, []string{s.Bin}, args) {
		words = append(words, shellquote.Quote(w))
	}
	command := strings.Join(words, " ")
	if dir != "" {
		command = "cd " + shellquote.Quote(dir) + " && " + command
	}
	return s.startTyped(pane, command, nohup, fmt.Sprint("wisp ", args))
}

// RunTyped types command, a shell command line, into pane, to run in the
// background with no input, and waits for it as agentRun says. what names
// it in a failure. It doesn't start wispd: its callers do, when they want
// it.
func (s *Sandbox) RunTyped(pane, command string, nohup bool, what string) (string, error) {
	s.T.Helper()
	return s.startTyped(pane, command, nohup, what)()
}

// startTyped is RunTyped that gives the wait rather than waiting.
func (s *Sandbox) startTyped(pane, command string, nohup bool, what string) func() (string, error) {
	s.T.Helper()
	n := agentRuns.Add(1)
	outFile, codeFile := s.Path(fmt.Sprintf("agent-%d.out", n)), s.Path(fmt.Sprintf("agent-%d.code", n))
	channel := fmt.Sprintf("wisp-agent-%d", n)
	script := fmt.Sprintf("{ %s; } >%s 2>&1; echo $? >%s; tmux -L %s wait-for -S %s",
		command, shellquote.Quote(outFile), shellquote.Quote(codeFile), shellquote.Quote(s.Sock), channel)
	run := "sh -c " + shellquote.Quote(script) + " </dev/null >/dev/null 2>&1 &"
	if nohup {
		run = "nohup " + run
	}
	s.Tmux("send-keys", "-t", pane, "-l", run)
	s.Tmux("send-keys", "-t", pane, "Enter")
	return func() (string, error) {
		s.T.Helper()
		return s.waitTyped(pane, channel, outFile, codeFile, what)
	}
}

func (s *Sandbox) waitTyped(pane, channel, outFile, codeFile, what string) (string, error) {
	s.T.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wait := exec.CommandContext(ctx, "tmux", "-L", s.Sock, "wait-for", channel)
	wait.Env = s.Env
	if err := wait.Run(); err != nil {
		// What the pane shows, and wisp's output so far, say why: the
		// shell's error, or the command still running.
		screen, cerr := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", pane)
		if cerr != nil {
			screen = "(capturing the pane: " + cerr.Error() + ")"
		}
		out, _ := os.ReadFile(outFile) // none when it never started
		s.T.Fatalf("waiting for %s in %s: %v\nthe pane shows:\n%s\nits output so far:\n%s", what, pane, err, screen, out)
	}
	out, err := os.ReadFile(outFile)
	if err != nil {
		s.T.Fatal(err)
	}
	code, err := os.ReadFile(codeFile)
	if err != nil {
		s.T.Fatal(err)
	}
	if c := strings.TrimSpace(string(code)); c != "0" {
		return strings.TrimSpace(string(out)), fmt.Errorf("exit status %s", c)
	}
	return strings.TrimSpace(string(out)), nil
}

// WaitFor waits up to 15 s for ok, and fails the test naming what.
func (s *Sandbox) WaitFor(what string, ok func() bool) {
	s.T.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			s.T.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// listedTask is the part of a task in wisp list --json that HasRecord
// reads: its repos' worktree paths.
type listedTask struct {
	Repos []struct {
		Path string `json:"path"`
	} `json:"repos"`
}

// HasRecord reports whether a task records a worktree at this path.
func (s *Sandbox) HasRecord(path string) bool {
	s.T.Helper()
	out, err := s.Wisp(s.Home, "list", "--all", "--json")
	if err != nil {
		s.T.Fatalf("wisp list: %v\n%s", err, out)
	}
	var tasks []listedTask
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		s.T.Fatalf("wisp list --json: %v\n%s", err, out)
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

// HasSession reports whether the sandbox's tmux has a session of this name.
func (s *Sandbox) HasSession(name string) bool {
	// The colon keeps a dot in the name (next.js/feat) from reading as a pane.
	_, err := s.Try(s.Home, "tmux", "-L", s.Sock, "has-session", "-t", "="+name+":")
	return err == nil
}

// SQL runs a statement on the sandbox's database.
func (s *Sandbox) SQL(query string, args ...any) {
	s.T.Helper()
	st, err := sqlite.Open(filepath.Join(s.Home, "state", "wisp", "wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(query, args...); err != nil {
		s.T.Fatal(err)
	}
}

// NoClaude makes `claude agents` fail in the sandbox, so the check runs
// without asking a real Claude. NewSandbox calls it; a test that replaced
// bin/claude calls it to put the failing one back.
func (s *Sandbox) NoClaude() { s.Write("bin/claude", "#!/bin/sh\nexit 1\n") }
