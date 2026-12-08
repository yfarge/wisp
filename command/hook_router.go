package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"wisp/store"
	"wisp/task"
	"wisp/taskhook"
)

// RunHookRouter handles `wisp _hook <PreToolUse|PostToolUse>`, the hook a
// task folder's settings run on every tool call: it runs the hooks of the
// repo the call is about (see taskhook.Route) and answers Claude Code with
// their result. Its own failures let the call through: a router problem
// mustn't stop all work.
func RunHookRouter(args []string) {
	defer func() {
		if recover() != nil {
			os.Exit(0)
		}
	}()
	if len(args) != 1 {
		os.Exit(0)
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(0)
	}
	res := routeHook(args[0], input, taskRepos, taskhook.ReadSettings, runRepoHook)
	os.Stdout.Write(res.Stdout)
	os.Stderr.Write(res.Stderr)
	os.Exit(res.Exit)
}

// routeHook routes one call. It runs on every tool call, so it looks up
// the task (repos, from the call's cwd) only for a call that could be
// about a repo; one it can't place goes through.
func routeHook(event string, input []byte, repos func(cwd string) ([]taskhook.RepoDir, error), settings func(dir string) ([]byte, error), run taskhook.Runner) taskhook.Result {
	if !taskhook.MayTarget(event, input) {
		return taskhook.Result{}
	}
	var in struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(input, &in) != nil || in.Cwd == "" {
		return taskhook.Result{}
	}
	rs, err := repos(in.Cwd)
	if err != nil || len(rs) == 0 {
		return taskhook.Result{}
	}
	return taskhook.Route(event, input, rs, settings, run)
}

// taskRepos are the worktrees of the task whose folder holds cwd. It
// reads the store and nothing else: no config, no import of old records.
func taskRepos(cwd string) ([]taskhook.RepoDir, error) {
	st, err := store.Open(store.DefaultPath())
	if err != nil {
		return nil, err
	}
	defer st.Close()
	t, err := currentTask(st, nil, cwd)
	if err != nil {
		return nil, err
	}
	members, err := task.Members(st, t.ID)
	if err != nil {
		return nil, err
	}
	var out []taskhook.RepoDir
	for _, m := range members {
		if m.Path != "" {
			out = append(out, taskhook.RepoDir{Name: m.RepoName, Dir: m.Path})
		}
	}
	return out, nil
}

// runRepoHook runs a repo's hook command as Claude Code would: with sh,
// in the repo's folder, CLAUDE_PROJECT_DIR set to it and the call on
// stdin. Past its timeout (600s when none is given) the hook and anything
// it started are killed, and it fails without blocking.
func runRepoHook(command, dir string, stdin []byte, timeout time.Duration) (int, []byte, []byte) {
	if timeout <= 0 {
		timeout = taskhook.DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CLAUDE_PROJECT_DIR="+dir)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Its own process group, so a timeout stops what it started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		fmt.Fprintf(&stderr, "timed out after %v", timeout)
		return 1, stdout.Bytes(), stderr.Bytes()
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.Bytes(), stderr.Bytes()
	case errors.As(err, &ee) && ee.ExitCode() >= 0:
		return ee.ExitCode(), stdout.Bytes(), stderr.Bytes()
	}
	fmt.Fprintf(&stderr, "%v", err)
	return 1, stdout.Bytes(), stderr.Bytes()
}
