// hook/hook.go
package hook

import (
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
	// Number is the workspace's number, 0 before its first setup.
	Number int
	// OldName is the name before a rename, for after-workspace-rename.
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

// workspaceVars are the variables Vars can set. Settings such as
// WISP_TMUX_SOCKET aren't among them, and pass through.
var workspaceVars = []string{"WISP_NAME", "WISP_REPO", "WISP_WORKTREE_PATH", "WISP_SESSION_NAME", "WISP_NUMBER", "WISP_OLD_NAME"}

// inherited is wisp's own environment without the workspace variables: wisp
// often runs inside a workspace, and a hook for another workspace mustn't
// see that one's number or old name.
func inherited() []string {
	var kept []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(workspaceVars, name) {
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
