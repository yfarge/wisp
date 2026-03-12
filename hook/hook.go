// hook/hook.go
package hook

import (
	"fmt"
	"os"
	"os/exec"
)

// Env contains the environment variables passed to hook commands.
type Env struct {
	Name         string
	Repo         string
	WorktreePath string
	SessionName  string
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

func runOne(cmdStr, workdir string, env Env) error {
	cmd := exec.Command("sh", "-c", cmdStr)
	cmd.Dir = workdir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(),
		"WS_NAME="+env.Name,
		"WS_REPO="+env.Repo,
		"WS_WORKTREE_PATH="+env.WorktreePath,
		"WS_SESSION_NAME="+env.SessionName,
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("hook command failed (%s): %w", cmdStr, err)
	}
	return nil
}
