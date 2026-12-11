package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/taskhook"
)

// RunHookRouter handles `wisp _hook <PreToolUse|PostToolUse>`, the hook a
// task folder's settings run on every tool call: it runs the hooks and
// applies the permission rules of the repo the call is about (see
// taskhook.Route) and answers Claude Code with their result.
//
// Agents may run it: Claude Code's hooks run it as the agent. Stage 7's
// caller check scopes it.
//
// It returns the exit code for Claude Code: a repo hook's 2 still blocks.
func RunHookRouter(args []string) int {
	return hookRouter(args, os.Stdin, os.Stdout, os.Stderr)
}

// hookTask is the task a call was made in: its name, id and worktrees.
type hookTask struct {
	Name  string
	ID    qid.Qid
	Repos []taskhook.RepoDir
}

// lookupHookTask, hookSettings and hookRecord are where the router finds
// a call's task and a worktree's settings, and records its events; tests
// replace them.
var (
	lookupHookTask = taskOfCwd
	hookSettings   = taskhook.ReadSettings
	hookRecord     = recordHookEvents
)

// hookRouter routes one call and returns the exit code for Claude Code.
// Every block is recorded as a hook_blocked event. Its own failures (bad
// input, a store it can't read, a crash) let the call through: they go
// to hook.log and a router_error event, since a router problem mustn't
// stop all work.
func hookRouter(args []string, stdin io.Reader, stdout, stderr io.Writer) (exit int) {
	hookEvent := strings.Join(args, " ")
	var t *hookTask
	defer func() {
		if r := recover(); r != nil {
			routerFailed(hookEvent, t, fmt.Sprintf("panic: %v", r), string(debug.Stack()))
			exit = 0
		}
	}()
	if len(args) != 1 {
		routerFailed(hookEvent, nil, fmt.Sprintf("want one hook event, got %q", args), "")
		return 0
	}
	input, err := io.ReadAll(stdin)
	if err != nil {
		routerFailed(hookEvent, nil, "reading the call: "+err.Error(), "")
		return 0
	}
	lookup := func(cwd string) (*hookTask, error) {
		var err error
		t, err = lookupHookTask(cwd)
		return t, err
	}
	res, err := routeHook(hookEvent, input, lookup, hookSettings, runRepoHook)
	if err != nil {
		routerFailed(hookEvent, t, err.Error(), "")
		return 0
	}
	// The answer first: whatever happens while recording can't lose it.
	stdout.Write(res.Stdout)
	stderr.Write(res.Stderr)
	func() {
		defer func() {
			if r := recover(); r != nil {
				logHook(fmt.Sprintf("%s: recording failed: %v", hookEvent, r), string(debug.Stack()))
			}
		}()
		for _, line := range res.Log {
			logHook(hookEvent+taskSuffix(t)+": "+line, "")
		}
		if len(res.Blocks) > 0 && t != nil {
			recordBlocks(hookEvent, input, t, res.Blocks)
		}
	}()
	return res.Exit
}

// taskSuffix names the task in a log line, when it's known.
func taskSuffix(t *hookTask) string {
	if t == nil {
		return ""
	}
	return " (" + t.Name + ")"
}

// routeHook routes one call. It runs on every tool call, so it looks up
// the task (from the call's cwd) only for a call that could be about a
// repo; one outside any task goes through. An error is the router's own:
// input that isn't JSON, or a task it couldn't look up.
func routeHook(event string, input []byte, lookup func(cwd string) (*hookTask, error), settings func(dir string) ([]byte, error), run taskhook.Runner) (taskhook.Result, error) {
	if !json.Valid(input) {
		return taskhook.Result{}, fmt.Errorf("the call isn't JSON: %.200q", input)
	}
	if !taskhook.MayTarget(event, input) {
		return taskhook.Result{}, nil
	}
	var in struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(input, &in) != nil || in.Cwd == "" {
		return taskhook.Result{}, nil
	}
	t, err := lookup(in.Cwd)
	if errors.Is(err, errNotInTask) || (err == nil && t == nil) {
		return taskhook.Result{}, nil
	}
	if err != nil {
		return taskhook.Result{}, fmt.Errorf("finding the task of %s: %v", in.Cwd, err)
	}
	if len(t.Repos) == 0 {
		return taskhook.Result{}, nil
	}
	return taskhook.Route(event, input, t.Repos, settings, run), nil
}

// taskOfCwd is the task whose folder holds cwd, with its worktrees. It
// reads the store and nothing else: no config, no import of old records.
func taskOfCwd(cwd string) (*hookTask, error) {
	st, err := sqlite.Open(sqlite.DefaultPath())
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
	ht := &hookTask{Name: t.Name, ID: t.ID.Qid()}
	for _, m := range members {
		if m.Path != "" {
			ht.Repos = append(ht.Repos, taskhook.RepoDir{Name: m.RepoName, Dir: m.Path})
		}
	}
	return ht, nil
}

// hookLog is the router's log, in logs/ beside wisp.db.
func hookLog() string { return stateLog("hook.log") }

// logErr records an error that work with nobody to tell (a hook, the
// 5-second check) can't return or print.
func logErr(what string, err error) {
	if err != nil {
		logHook(what+": "+err.Error(), "")
	}
}

// logHook adds a line to hook.log, and more (a stack) under it. It
// can't fail the call: a log it can't write is dropped.
func logHook(line, more string) {
	if os.MkdirAll(filepath.Dir(hookLog()), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(hookLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
	if more = strings.TrimSpace(more); more != "" {
		fmt.Fprintf(f, "%s\n", more)
	}
}

// routerFailed logs a router error of its own and records a router_error
// event, under the task when it's known.
func routerFailed(hookEvent string, t *hookTask, msg, more string) {
	defer func() { _ = recover() }() // reporting a failure mustn't be one
	logHook(fmt.Sprintf("%s%s: %s; let the call through", hookEvent, taskSuffix(t), msg), more)
	e := eventlog.Event{Kind: eventlog.RouterError, Detail: map[string]any{"event": hookEvent, "error": msg}}
	if t != nil {
		e.Task, e.TaskID = t.Name, t.ID
	}
	hookRecord(e)
}

// recordBlocks records each block as a hook_blocked event.
func recordBlocks(hookEvent string, input []byte, t *hookTask, blocks []taskhook.Block) {
	var in struct {
		Tool string `json:"tool_name"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		logErr("reading the blocked call", err) // the events still record, without the tool
	}
	var es []eventlog.Event
	for _, b := range blocks {
		es = append(es, eventlog.Event{Kind: eventlog.HookBlocked, Task: t.Name, TaskID: t.ID, Repo: b.Repo,
			Detail: map[string]any{"event": hookEvent, "tool": in.Tool, "hook": b.Hook, "repo": b.Repo, "target": b.Target}})
	}
	hookRecord(es...)
}

// recordHookEvents adds the router's events to the log, by the task's
// agent. A failure goes to hook.log, never to Claude Code: the router's
// stderr is its answer.
func recordHookEvents(es ...eventlog.Event) {
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		logHook("can't record "+es[0].Kind+": "+err.Error(), "")
		return
	}
	defer st.Close()
	by := currentActor(st)
	by.Kind = actor.Agent // a hook call is always an agent's
	for _, e := range es {
		e.Actor = by
		if err := eventlog.Record(st.DB, e); err != nil {
			logHook("can't record "+e.Kind+": "+err.Error(), "")
		}
	}
}

// runRepoHook runs a repo's hook command as Claude Code would: with sh
// (or, in the exec form, given args, the command itself with them and no
// shell), in the repo's folder, CLAUDE_PROJECT_DIR set to it and the call
// on stdin. Past its timeout (600s when none is given) the hook and
// anything it started are killed, and it fails without blocking.
func runRepoHook(command string, args []string, dir string, stdin []byte, timeout time.Duration) (int, []byte, []byte) {
	if timeout <= 0 {
		timeout = taskhook.DefaultTimeout
	}
	return scripts.RunHook(scripts.Hook{Command: command, Args: args, Dir: dir, Stdin: stdin, Timeout: timeout})
}
