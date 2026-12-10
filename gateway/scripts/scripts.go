// Package scripts builds and runs the commands wisp starts for hooks and
// setup: global and repo hook commands, setup scripts, and the repo hook
// commands that Claude Code events route to.
package scripts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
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
}

// Resolve returns the global and per-repo hook commands for a given event.
func Resolve(event string, global map[string][]string, repoHooks map[string][]string) ([]string, []string) {
	return global[event], repoHooks[event]
}

// Run executes global hooks followed by repo hooks sequentially.
// If any command fails, execution stops and the error is returned.
func Run(globalCmds, repoCmds []string, workdir string, env Env) error {
	for _, cmdStr := range globalCmds {
		if err := runOne(cmdStr, workdir, env); err != nil {
			return err
		}
	}
	for _, cmdStr := range repoCmds {
		if err := runOne(cmdStr, workdir, env); err != nil {
			return err
		}
	}
	return nil
}

// Command builds the process for one hook or setup command: sh -c, behind
// the exec prefix if one is set, in workdir, with the WISP_* variables.
func Command(cmdStr, workdir string, env Env) *exec.Cmd {
	argv := append(strings.Fields(env.Exec), "sh", "-c", cmdStr)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = workdir
	cmd.Env = append(inherited(), env.Vars()...)
	return cmd
}

// worktreeVars are the variables Vars can set. Settings such as
// WISP_TMUX_SOCKET aren't among them, and pass through.
var worktreeVars = []string{"WISP_NAME", "WISP_REPO", "WISP_WORKTREE_PATH", "WISP_SESSION_NAME", "WISP_NUMBER", "WISP_OLD_NAME"}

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
	return vars
}

func runOne(cmdStr, workdir string, env Env) error {
	cmd := Command(cmdStr, workdir, env)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("hook command failed (%s): %w", cmdStr, err)
	}
	return nil
}

// HookCommand builds the process for a repo's hook command as Claude Code
// would run it: through sh -c when args is nil, else the command itself
// with args and no shell. The caller sets its directory, environment and
// pipes.
func HookCommand(ctx context.Context, command string, args []string) *exec.Cmd {
	if args != nil {
		return exec.CommandContext(ctx, command, args...)
	}
	return exec.CommandContext(ctx, "sh", "-c", command)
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
