// Package scripts builds and runs the commands wisp starts for setup,
// teardown and hooks: global and repo commands, and the repo hook
// commands that Claude Code events route to. A workflow runs its scripts
// through RunContext, under the run's deadline, in a process group of
// their own with no terminal input. RunContext and RunCommand take the
// environment and the output of the run in their context (package
// stdio): in wispd, the run's caller's and its watchers'; elsewhere,
// wisp's own. RunLogged is setup's runner: it writes each command's
// output to the terminal and a log. HoldLock takes setup's lock in a
// file (ErrRunning when another process holds it).
//
// A deadline, or a hook's timeout, kills the command's process group: its
// shell and what it started in that group. It doesn't reach a process
// that left the group (one that called setsid, or a daemon a script
// started that made a group of its own), which outlives the command.
// Where the leader's exit can't be waited for without reaping it (a
// platform other than macOS and Linux, or that wait failing), nothing is
// killed: the command runs on until it ends by itself, so as not to
// signal a group id another process may have been given.
package scripts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"wisp/lib/common/stdio"
)

// Env contains the environment variables passed to hook commands.
type Env struct {
	Name         string
	Repo         string
	WorktreePath string
	SessionName  string
	// Exec, if set, goes in front of every command (from config "exec").
	Exec string
	// Number is the worktree's number, 0 before its first setup.
	Number int
	// OldName is the name before a rename, for after-worktree-rename.
	OldName string
	// TaskQID is the task's qid.
	TaskQID string
	// TaskDisplayID is the task's display id. It stays the same across
	// renames, and scripts name databases by it.
	TaskDisplayID string
}

// Resolve returns the global and per-repo hook commands for a given event.
func Resolve(event string, global map[string][]string, repoHooks map[string][]string) ([]string, []string) {
	return global[event], repoHooks[event]
}

// Run executes global commands followed by repo commands sequentially.
// If any command fails, execution stops and the error, which starts with
// label (such as "teardown"), is returned.
func Run(label string, globalCmds, repoCmds []string, workdir string, env Env) error {
	ctx := context.Background()
	for _, cmdStr := range globalCmds {
		if err := runOne(ctx, label, cmdStr, workdir, env); err != nil {
			return err
		}
	}
	for _, cmdStr := range repoCmds {
		if err := runOne(ctx, label, cmdStr, workdir, env); err != nil {
			return err
		}
	}
	return nil
}

// RunContext is Run under ctx's deadline, in its own process group, with
// no terminal input, and with the environment and output of ctx's run
// (stdio); past the deadline it ends that group, which it started. A
// process a command leaves in the background that still holds its output
// doesn't hold RunContext up: after drainGrace its output goes nowhere,
// and the command counts as done. A terminal's Ctrl-C reaches its foreground group, so a script
// in a group of its own isn't stopped by it, and finishes. Past the
// deadline the error wraps ctx's, and no later command runs.
func RunContext(ctx context.Context, label string, globalCmds, repoCmds []string, workdir string, env Env) error {
	for _, cmdStr := range slices.Concat(globalCmds, repoCmds) {
		if err := runOneContext(ctx, label, cmdStr, workdir, env); err != nil {
			return err
		}
	}
	return nil
}

func runOneContext(ctx context.Context, label, cmdStr, workdir string, env Env) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s command not run (%s): %w", label, cmdStr, err)
	}
	cmd := command(ctx, cmdStr, workdir, env)
	toOutput(ctx, cmd)
	cmd.Stdin = nil // /dev/null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	killed, err := waitGroup(ctx, cmd, nil)
	err = leftOutput(err)
	if killed {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	return nil
}

// command builds the process for one hook or setup command: sh -c, behind
// the exec prefix if one is set, in workdir, with the environment of ctx's
// run and the WISP_* variables. The program is found on that
// environment's PATH.
func command(ctx context.Context, cmdStr, workdir string, env Env) *exec.Cmd {
	argv := append(strings.Fields(env.Exec), "sh", "-c", cmdStr)
	cmd := exec.Command(argv[0], argv[1:]...)
	if path, err := stdio.LookPath(ctx, argv[0]); err != nil {
		cmd.Err = err
	} else {
		cmd.Path = path
	}
	cmd.Dir = workdir
	cmd.Env = append(inherited(ctx), env.Vars()...)
	return cmd
}

// toOutput sends cmd's stdout and stderr to ctx's run's (stdio). A file,
// as the CLI's terminal, the command writes to itself. A writer that isn't
// a file (wispd's run's watchers) is copied to through a pipe, and Wait
// gives up on a pipe drainGrace after the command exits, rather than wait
// for a process it left in the background: the pipe is then closed, so
// such a process loses its output, and a write after that gets SIGPIPE.
func toOutput(ctx context.Context, cmd *exec.Cmd) {
	cmd.Stdout, cmd.Stderr = stdio.Stdout(ctx), stdio.Stderr(ctx)
	cmd.WaitDelay = drainGrace
}

// leftOutput is err, but nil for a command that succeeded and left its
// output to a process in the background, which wisp doesn't wait for.
func leftOutput(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// worktreeVars are the variables Vars can set. Settings such as
// WISP_TMUX_SOCKET aren't among them, and pass through.
var worktreeVars = []string{"WISP_NAME", "WISP_REPO", "WISP_WORKTREE_PATH", "WISP_SESSION_NAME", "WISP_NUMBER", "WISP_OLD_NAME", "WISP_TASK_QID", "WISP_TASK_DISPLAY_ID"}

// inherited is the environment of ctx's run (stdio.Env: wisp's own,
// outside wispd) without the worktree variables: wisp often runs inside a
// worktree, and a hook for another worktree mustn't see that one's number
// or old name.
func inherited(ctx context.Context) []string {
	var kept []string
	for _, kv := range stdio.Env(ctx) {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(worktreeVars, name) {
			kept = append(kept, kv)
		}
	}
	return kept
}

// Vars are the WISP_* environment variables every hook and setup command gets.
func (e Env) Vars() []string {
	vars := []string{
		"WISP_NAME=" + e.Name,
		"WISP_REPO=" + e.Repo,
		"WISP_WORKTREE_PATH=" + e.WorktreePath,
		"WISP_SESSION_NAME=" + e.SessionName,
	}
	if e.Number > 0 {
		vars = append(vars, "WISP_NUMBER="+strconv.Itoa(e.Number))
	}
	if e.OldName != "" {
		vars = append(vars, "WISP_OLD_NAME="+e.OldName)
	}
	if e.TaskQID != "" {
		vars = append(vars, "WISP_TASK_QID="+e.TaskQID)
	}
	if e.TaskDisplayID != "" {
		vars = append(vars, "WISP_TASK_DISPLAY_ID="+e.TaskDisplayID)
	}
	return vars
}

// Map is Vars by name: what wispd sends the process that runs a setup.
func (e Env) Map() map[string]string {
	m := map[string]string{}
	for _, kv := range e.Vars() {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// EnvFrom reads back the Env whose Map vars is, with exec, the exec
// prefix, which isn't a variable.
func EnvFrom(vars map[string]string, exec string) Env {
	n, _ := strconv.Atoi(vars["WISP_NUMBER"])
	return Env{
		Name:          vars["WISP_NAME"],
		Repo:          vars["WISP_REPO"],
		WorktreePath:  vars["WISP_WORKTREE_PATH"],
		SessionName:   vars["WISP_SESSION_NAME"],
		Exec:          exec,
		Number:        n,
		OldName:       vars["WISP_OLD_NAME"],
		TaskQID:       vars["WISP_TASK_QID"],
		TaskDisplayID: vars["WISP_TASK_DISPLAY_ID"],
	}
}

func runOne(ctx context.Context, label, cmdStr, workdir string, env Env) error {
	cmd := command(ctx, cmdStr, workdir, env)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	return nil
}

// RunCommand runs one setup command like a hook: sh -c, behind the exec
// prefix if one is set, in workdir, with the environment of ctx's run and
// the WISP_* variables. Its output goes to out and it has no stdin. The
// error is the command's own, so ExitCode reads its exit code.
func RunCommand(ctx context.Context, cmdStr, workdir string, env Env, out io.Writer) error {
	cmd := command(ctx, cmdStr, workdir, env)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Stdin = nil
	return cmd.Run()
}

// Hook is a repo's hook command as Claude Code would run it.
type Hook struct {
	// Command runs through sh -c when Args is nil, else it is the program
	// itself, run with Args and no shell.
	Command string
	Args    []string
	// Dir is the folder it runs in; CLAUDE_PROJECT_DIR is set to it.
	Dir string
	// Stdin is the call, as Claude Code would pipe it.
	Stdin []byte
	// Timeout must be positive.
	Timeout time.Duration
}

// RunHook runs a repo's hook command and returns its exit code and output.
// Past its timeout the hook and anything it started are killed, and it
// fails with code 1 and "timed out after" on stderr. A hook that can't
// start, or that a signal ended, also fails with code 1 and the error on
// stderr. An error writing its input, unless it exited without reading
// it (EPIPE), is added to stderr, and never takes the place of the hook's
// own answer: an exit 2 stays 2, and what it printed stays; only a hook
// that exited 0 and printed nothing fails for it, with code 1.
func RunHook(h Hook) (code int, stdout, stderr []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), h.Timeout)
	defer cancel()
	var cmd *exec.Cmd
	if h.Args != nil {
		cmd = exec.Command(h.Command, h.Args...)
	} else {
		cmd = exec.Command("sh", "-c", h.Command)
	}
	cmd.Dir = h.Dir
	cmd.Env = append(os.Environ(), "CLAUDE_PROJECT_DIR="+h.Dir)
	var outBuf, errBuf bytes.Buffer
	// Its own process group, so a timeout stops what it started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Its stdin and output go through pipes this call owns, so exec copies
	// nothing and Wait waits on no copy. waitGroup can then end the group
	// while a process the hook left behind still holds any of them, before
	// Wait reaps the hook; and closing them here ends a copy still waiting
	// on such a process.
	var pipes [3][2]*os.File // stdin, stdout, stderr: read end, write end
	for i := range pipes {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(pipes[:i])
			return 1, nil, []byte(err.Error())
		}
		pipes[i] = [2]*os.File{r, w}
	}
	defer closeAll(pipes[:])
	inR, inW := pipes[0][0], pipes[0][1]
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, pipes[1][1], pipes[2][1]
	err := cmd.Start()
	for _, f := range []*os.File{inR, pipes[1][1], pipes[2][1]} {
		f.Close() // the hook's ends
	}
	if err != nil {
		fmt.Fprintf(&errBuf, "%v", err)
		return 1, nil, errBuf.Bytes()
	}
	drained := make(chan struct{})
	var copies sync.WaitGroup
	var inErr error // written before copies.Wait returns, read after <-drained
	copies.Go(func() {
		// A hook that exits without reading its input (EPIPE) is no
		// failure, and a pipe closed here (os.ErrClosed) is RunHook giving
		// up on a hook it has its answer for already.
		if err := writeStdin(inW, h.Stdin); err != nil && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, os.ErrClosed) {
			inErr = err
		}
		inW.Close()
	})
	copies.Go(func() { _, _ = io.Copy(&outBuf, pipes[1][0]) })
	copies.Go(func() { _, _ = io.Copy(&errBuf, pipes[2][0]) })
	go func() { copies.Wait(); close(drained) }()
	killed, err := waitGroup(ctx, cmd, drained)
	closeAll(pipes[:]) // ends a copy still waiting on a process that left the group, or outlived the hook
	<-drained
	if killed {
		fmt.Fprintf(&errBuf, "timed out after %v", h.Timeout)
		return 1, outBuf.Bytes(), errBuf.Bytes()
	}
	code = 1
	c, isExit := ExitCode(err)
	switch {
	case err == nil:
		code = 0
	case isExit && c >= 0:
		code = c
	default:
		fmt.Fprintf(&errBuf, "%v", err)
	}
	if inErr != nil {
		// The hook's own answer stands, so one that blocks still blocks:
		// only a hook that exited 0 saying nothing fails for it.
		if errBuf.Len() > 0 && !bytes.HasSuffix(errBuf.Bytes(), []byte("\n")) {
			errBuf.WriteByte('\n')
		}
		fmt.Fprintf(&errBuf, "writing the hook's input: %v", inErr)
		if code == 0 && len(bytes.TrimSpace(outBuf.Bytes())) == 0 {
			code = 1
		}
	}
	return code, outBuf.Bytes(), errBuf.Bytes()
}

// writeStdin writes a hook's input to the write end of its stdin pipe;
// tests stand in for it.
var writeStdin = func(w *os.File, b []byte) error {
	_, err := w.Write(b)
	return err
}

// closeAll closes each pipe's two ends; one closed already is left so.
func closeAll(pipes [][2]*os.File) {
	for _, p := range pipes {
		for _, f := range p {
			if f != nil {
				_ = f.Close()
			}
		}
	}
}

// ExitCode is the exit code of a command that ran and failed. ok is false
// when err isn't an exit failure (it didn't start, or is nil). The code is
// -1 when a signal ended the command.
func ExitCode(err error) (code int, ok bool) {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), true
	}
	return 0, false
}
