// Package scripts builds and runs the commands wisp starts for setup,
// teardown and hooks: global and repo commands, and the repo hook
// commands that Claude Code events route to. A workflow runs its scripts
// through RunContext, under the run's deadline, in a process group of
// their own.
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
	for _, cmdStr := range globalCmds {
		if err := runOne(label, cmdStr, workdir, env); err != nil {
			return err
		}
	}
	for _, cmdStr := range repoCmds {
		if err := runOne(label, cmdStr, workdir, env); err != nil {
			return err
		}
	}
	return nil
}

// RunContext is Run under ctx's deadline, in its own process group, with
// no terminal input; past the deadline it ends that group, which it
// started. A terminal's Ctrl-C reaches its foreground group, so a script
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
	cmd := command(cmdStr, workdir, env)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Stdin = nil // /dev/null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	killed, err := waitGroup(ctx, cmd, nil)
	if killed {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	return nil
}

// command builds the process for one hook or setup command: sh -c, behind
// the exec prefix if one is set, in workdir, with the WISP_* variables.
func command(cmdStr, workdir string, env Env) *exec.Cmd {
	argv := append(strings.Fields(env.Exec), "sh", "-c", cmdStr)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = workdir
	cmd.Env = append(inherited(), env.Vars()...)
	return cmd
}

// worktreeVars are the variables Vars can set. Settings such as
// WISP_TMUX_SOCKET aren't among them, and pass through.
var worktreeVars = []string{"WISP_NAME", "WISP_REPO", "WISP_WORKTREE_PATH", "WISP_SESSION_NAME", "WISP_NUMBER", "WISP_OLD_NAME", "WISP_TASK_QID", "WISP_TASK_DISPLAY_ID"}

// inherited is wisp's own environment without the worktree variables: wisp
// often runs inside a worktree, and a hook for another worktree mustn't
// see that one's number or old name.
func inherited() []string {
	var kept []string
	for _, kv := range os.Environ() {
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

func runOne(label, cmdStr, workdir string, env Env) error {
	cmd := command(cmdStr, workdir, env)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s command failed (%s): %w", label, cmdStr, err)
	}
	return nil
}

// RunCommand runs one setup command like a hook: sh -c, behind the exec
// prefix if one is set, in workdir, with the WISP_* variables. Its output
// goes to out and it has no stdin. The error is the command's own, so
// ExitCode reads its exit code.
func RunCommand(cmdStr, workdir string, env Env, out io.Writer) error {
	cmd := command(cmdStr, workdir, env)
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
// stderr.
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
	cmd.Stdin = bytes.NewReader(h.Stdin)
	var outBuf, errBuf bytes.Buffer
	// Its own process group, so a timeout stops what it started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Its output comes through pipes read here rather than exec's, so
	// waitGroup can end the group while a process the hook left behind
	// still holds them, before Wait reaps the hook.
	outR, outW, err := os.Pipe()
	if err != nil {
		return 1, nil, []byte(err.Error())
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return 1, nil, []byte(err.Error())
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		fmt.Fprintf(&errBuf, "%v", err)
		return 1, nil, errBuf.Bytes()
	}
	drained := make(chan struct{})
	var copies sync.WaitGroup
	for _, p := range []struct {
		r   *os.File
		buf *bytes.Buffer
	}{{outR, &outBuf}, {errR, &errBuf}} {
		copies.Go(func() { _, _ = io.Copy(p.buf, p.r) })
	}
	go func() { copies.Wait(); close(drained) }()
	killed, err := waitGroup(ctx, cmd, drained)
	outR.Close() // ends a copy still waiting on a process that left the group
	errR.Close()
	<-drained
	if killed {
		fmt.Fprintf(&errBuf, "timed out after %v", h.Timeout)
		return 1, outBuf.Bytes(), errBuf.Bytes()
	}
	c, isExit := ExitCode(err)
	switch {
	case err == nil:
		return 0, outBuf.Bytes(), errBuf.Bytes()
	case isExit && c >= 0:
		return c, outBuf.Bytes(), errBuf.Bytes()
	}
	fmt.Fprintf(&errBuf, "%v", err)
	return 1, outBuf.Bytes(), errBuf.Bytes()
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
