package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"wisp/lib/client"
	"wisp/lib/domain-repo/permissions"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
	"wisp/taskhook"
)

// RunHookRouter handles `wisp _hook <PreToolUse|PostToolUse>`, the hook a
// task folder's settings run on every tool call. It asks wispd which
// repos the call is about, with their hooks and what their permission
// rules say (POST /v1/router, within routerBudget), runs those hooks
// itself, in each repo's folder, and answers Claude Code with their result
// (taskhook.Run). It never opens the store: its blocks and its own
// failures are posted to wispd, which records them.
//
// Agents may run it: Claude Code's hooks run it as the agent. Stage 7's
// caller check scopes it.
//
// It returns the exit code for Claude Code: a repo hook's 2 still blocks.
func RunHookRouter(args []string) int {
	reach, err := defaultHookReach()
	if err != nil {
		// No state folder: wispd misses every call, and nothing spools.
		logErr("finding wispd", err)
		reach = hookReach{kick: detachedKick, budget: hookBudget(), now: time.Now, getenv: os.Getenv}
	}
	return hookRouter(args, os.Stdin, os.Stdout, os.Stderr,
		hookRouterDeps{reach: reach, budget: routerBudget(), run: runRepoHook, pane: tmux.ReadPane})
}

// hookRouterDeps are what _hook works with, passed in (R14): how it
// reaches wispd, and posts or spools its envelopes (reach, within the hook
// budget); how long it waits for wispd's answer (budget: routerBudget);
// how it runs a repo's hook; and how it reads its tmux pane.
type hookRouterDeps struct {
	reach  hookReach
	budget time.Duration
	run    taskhook.Runner
	pane   func(target string) (tmux.Pane, error)
}

// routerAsk is PreToolUse's answer when wispd misses the call (Decision
// 22): it asks you, and never allows.
const routerAsk = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"wisp couldn't reach wispd; asking you"}}`

// hookRouter routes one call and returns the exit code for Claude Code.
// A call that no repo can be about (MayTarget) is answered without asking
// wispd. When wispd misses the call (down, past the budget, a wispd
// without the route or of another API, or one failing), PreToolUse asks
// you and runs no hook, and PostToolUse is spooled for wispd and runs no
// hook: wispd's answer is the list of hooks to run. When wispd refuses the
// call (any other 4xx) or answers with what this build can't read,
// PreToolUse asks you too: no path skips a repo's rules and lets the call
// run. Every block is posted to wispd as a router envelope, which it
// records as hook_blocked. The router's own failures (bad input, a crash,
// and a PostToolUse wispd refused) let the call through: they go to
// hook.log and are posted for wispd to record as router_error, since a
// router problem mustn't stop all work. So is a PreToolUse wispd refused,
// once it has asked you.
func hookRouter(args []string, stdin io.Reader, stdout, stderr io.Writer, d hookRouterDeps) (exit int) {
	hookEvent := strings.Join(args, " ")
	var task, cwd string // the call's task, once wispd names it, and its folder
	defer func() {
		if r := recover(); r != nil {
			d.failed(hookEvent, task, cwd, fmt.Sprintf("panic: %v", r), string(debug.Stack()))
			exit = 0
		}
	}()
	if len(args) != 1 {
		d.failed(hookEvent, "", "", fmt.Sprintf("want one hook event, got %q", args), "")
		return 0
	}
	input, err := io.ReadAll(stdin)
	if err != nil {
		d.failed(hookEvent, "", "", "reading the call: "+err.Error(), "")
		return 0
	}
	if !json.Valid(input) {
		d.failed(hookEvent, "", "", fmt.Sprintf("the call isn't JSON: %.200q", input), "")
		return 0
	}
	if !permissions.MayTarget(hookEvent, input) {
		return 0
	}
	var in struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(input, &in) != nil || in.Cwd == "" {
		return 0
	}
	cwd = in.Cwd
	sent, err := routerInput(input)
	if err != nil {
		d.failed(hookEvent, "", cwd, err.Error(), "")
		return 0
	}
	ans, err := d.reach.clientAs("router").PostRouter(context.Background(), d.budget,
		wire.RouterCall{Event: hookEvent, Cwd: cwd, Input: sent})
	if errors.Is(err, client.ErrMissed) {
		d.missed(hookEvent, input, stdout, err)
		return 0
	}
	if err != nil {
		d.noAnswer(hookEvent, cwd, stdout, "no answer from wispd: "+err.Error())
		return 0
	}
	task = ans.Task
	res := taskhook.Run(hookEvent, routerAnswer(ans), input, d.run)
	// The answer first: whatever happens while recording can't lose it.
	_, _ = stdout.Write(res.Stdout)
	_, _ = stderr.Write(res.Stderr)
	func() {
		defer func() {
			if r := recover(); r != nil {
				logHook(fmt.Sprintf("%s: recording failed: %v", hookEvent, r), string(debug.Stack()))
			}
		}()
		for _, line := range res.Log {
			logHook(hookEvent+taskSuffix(task)+": "+line, "")
		}
		if len(res.Blocks) > 0 {
			d.postBlocks(hookEvent, input, cwd, res.Blocks)
		}
	}()
	return res.Exit
}

// routerInput is what _hook sends wispd of a call: its tool_name,
// tool_input and cwd, the fields wispd decides by, never the rest of
// Claude's input (F15).
func routerInput(input []byte) (json.RawMessage, error) {
	var in struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input,omitempty"`
		Cwd   string          `json:"cwd"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, fmt.Errorf("reading the call: %w", err)
	}
	return json.Marshal(in)
}

// routerAnswer is wispd's answer as taskhook runs it.
func routerAnswer(a wire.RouterAnswer) taskhook.Answer {
	var out taskhook.Answer
	for _, r := range a.Repos {
		repo := taskhook.Repo{Name: r.Name, Dir: r.Dir, Hooks: r.Hooks, Error: r.Error}
		if r.Rule != nil {
			repo.Decision, repo.Rule = r.Rule.Decision, r.Rule.Rule
		}
		out.Repos = append(out.Repos, repo)
	}
	return out
}

// missed answers a call wispd missed, and logs why, without the call's
// input. PreToolUse asks you and kicks launchd; PostToolUse spools the
// call, with only the fields that name it, for wispd to apply when it
// starts (and kicks). Neither runs a repo hook.
func (d hookRouterDeps) missed(hookEvent string, input []byte, stdout io.Writer, why error) {
	if hookEvent != "PostToolUse" {
		_, _ = io.WriteString(stdout, routerAsk)
		logHook(fmt.Sprintf("%s: wispd didn't answer (%v); asked you", hookEvent, why), "")
		if d.reach.paths.Spool != "" {
			kickQuietly(d.reach.paths, d.reach.kick, d.reach.now())
		}
		return
	}
	logHook(fmt.Sprintf("%s: wispd didn't answer (%v); spooled the call and ran no repo hook", hookEvent, why), "")
	var call wire.RouterPostToolUse
	_ = json.Unmarshal(input, &call) // input is JSON: what doesn't fit is left out
	env, err := d.envelope(hookEvent, call)
	if err != nil {
		logErr("spooling "+hookEvent, err)
		return
	}
	d.reach.spool(env)
}

// noAnswer answers a call wispd refused, or answered with what this build
// can't read: wispd is up, so nothing is kicked or spooled, and no repo
// hook runs. PreToolUse asks you, since no repo's rules were read;
// PostToolUse lets the call through. Either is a router error (failed).
func (d hookRouterDeps) noAnswer(hookEvent, cwd string, stdout io.Writer, msg string) {
	if hookEvent == "PostToolUse" {
		d.failed(hookEvent, "", cwd, msg, "")
		return
	}
	_, _ = io.WriteString(stdout, routerAsk)
	d.report(hookEvent, "", cwd, msg, "", "asked you")
}

// failed is a router error of its own after which the call goes through
// (report).
func (d hookRouterDeps) failed(hookEvent, task, cwd, msg, more string) {
	d.report(hookEvent, task, cwd, msg, more, "let the call through")
}

// report logs a router error of its own, under the task when it's known,
// with what the router answered (outcome), and posts it for wispd to
// record as router_error, with the call's folder, which names its task,
// when the router read one.
func (d hookRouterDeps) report(hookEvent, task, cwd, msg, more, outcome string) {
	defer func() { _ = recover() }() // reporting a failure mustn't be one
	logHook(fmt.Sprintf("%s%s: %s; %s", hookEvent, taskSuffix(task), msg, outcome), more)
	d.post(wire.EventRouterError, wire.RouterFailed{Event: hookEvent, Error: msg, Cwd: cwd})
}

// postBlocks posts the call's blocks for wispd to record, each as a
// hook_blocked event.
func (d hookRouterDeps) postBlocks(hookEvent string, input []byte, cwd string, blocks []taskhook.Block) {
	var in struct {
		Tool string `json:"tool_name"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		logErr("reading the blocked call", err) // the blocks still post, without the tool
	}
	b := wire.RouterBlocked{Event: hookEvent, Tool: in.Tool, Cwd: cwd}
	for _, bl := range blocks {
		b.Blocks = append(b.Blocks, wire.RouterBlock{Repo: bl.Repo, Hook: bl.Hook, Target: bl.Target})
	}
	d.post(wire.EventRouterBlocked, b)
}

// post gives wispd one of the router's envelopes, within the hook budget,
// or spools it (postHook). What wispd says of it goes to hook.log.
func (d hookRouterDeps) post(event string, payload any) {
	env, err := d.envelope(event, payload)
	if err != nil {
		logErr("posting the router's "+event, err)
		return
	}
	if ans, ok := d.reach.postHook(context.Background(), env, ""); ok && ans.Error != nil {
		logHook("posting the router's "+event+": "+ans.Error.Message, "")
	}
}

// envelope is one of the router's envelopes, from the tmux pane it runs
// in, read now: wispd names the pane's agent by it.
func (d hookRouterDeps) envelope(event string, payload any) (wire.HookEnvelope, error) {
	var p tmux.Pane
	if target := d.reach.getenv("TMUX_PANE"); target != "" {
		var err error
		if p, err = d.pane(target); err != nil {
			logErr("reading the router's pane", err) // its envelope names none
			p = tmux.Pane{}
		}
	}
	return d.reach.newHookEnvelope(wire.HarnessRouter, event, payload, p)
}

// taskSuffix names the task in a log line, when it's known.
func taskSuffix(task string) string {
	if task == "" {
		return ""
	}
	return " (" + task + ")"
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
