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
	"slices"
	"strings"
	"time"

	"wisp/lib/client"
	"wisp/lib/domain-repo/permissions"
	"wisp/lib/gateway/claude"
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

// routerAsk is PreToolUse's answer when no repo's rules were read: wispd
// missed the call (Decision 22), refused it, or the router failed on its
// own first. It asks you, and never allows.
const routerAsk = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"wisp couldn't reach wispd; asking you"}}`

// hookRouter routes one call and returns the exit code for Claude Code.
// Every tool's call is sent to wispd, which keeps its calls in flight (the
// 7b.40 ruling); of a call no repo can be about (MayTarget) only what
// names it, and wispd answers it no repo. When wispd misses the call
// (down, past the budget, or a wispd without the route or of another
// API), it is spooled for wispd and runs no hook: wispd's answer is the
// list of hooks to run. PreToolUse then asks you, unless no repo can be
// about the call and it was spooled; one it couldn't spool is also
// reported as router_error. When wispd refuses the call (any other 4xx),
// fails it (5xx: as a call it can't record), or answers with what this
// build can't read, PreToolUse asks you too, and the failure is reported
// as router_error, so wispd marks the agents unsure (7b.40 N1). So do the router's own failures before any
// repo's rules were read: a bad argument count, a stdin it can't read,
// input that isn't JSON, a tool call with no cwd, and a crash
// before the answer is written. No path skips a repo's rules and lets the
// call run. On PostToolUse those failures let the call through, since a
// router problem mustn't stop all work. Every block is posted to wispd as
// a router envelope, which it records as hook_blocked; every failure of
// the router's own goes to hook.log and is posted for wispd to record as
// router_error. Neither holds a byte of the call beyond its tool and
// folder: an error about the call gives its kind and its length.
func hookRouter(args []string, stdin io.Reader, stdout, stderr io.Writer, d hookRouterDeps) (exit int) {
	hookEvent := strings.Join(args, " ")
	// Only PreToolUse can ask: its answer is the only one that decides.
	pre := len(args) > 0 && args[0] == "PreToolUse"
	out := &writeOnce{w: stdout}
	var task, cwd string // the call's task, once wispd names it, and its folder
	defer func() {
		if r := recover(); r != nil {
			msg, stack := fmt.Sprintf("panic: %v", r), string(debug.Stack())
			if out.wrote { // the answer written stands
				d.report(hookEvent, task, cwd, msg, stack, "kept the answer it wrote")
			} else { // with none, PreToolUse asks
				d.unread(hookEvent, pre, stdout, task, cwd, msg, stack)
			}
			exit = 0
		}
	}()
	if len(args) != 1 {
		d.unread(hookEvent, pre, out, "", "", fmt.Sprintf("want one hook event, got %q", args), "")
		return 0
	}
	input, err := io.ReadAll(stdin)
	if err != nil {
		d.unread(hookEvent, pre, out, "", "", "reading the call: "+err.Error(), "")
		return 0
	}
	if !json.Valid(input) {
		d.unread(hookEvent, pre, out, "", "", callError("the call isn't JSON", input), "")
		return 0
	}
	if !slices.Contains(permissions.ToolEvents, hookEvent) {
		return 0
	}
	var in struct {
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		d.unread(hookEvent, pre, out, "", "", callError("the call's cwd isn't a string", input), "")
		return 0
	}
	if in.Cwd == "" {
		d.unread(hookEvent, pre, out, "", "", callError("the call has no cwd", input), "")
		return 0
	}
	cwd = in.Cwd
	sent, err := routerInput(hookEvent, input)
	if err != nil {
		d.unread(hookEvent, pre, out, "", cwd, callError("the call's tool_name or tool_input isn't what Claude sends", input), "")
		return 0
	}
	ans, err := d.reach.clientAs("router").PostRouter(context.Background(), d.budget,
		wire.RouterCall{Event: hookEvent, Cwd: cwd, Input: sent})
	if errors.Is(err, client.ErrMissed) {
		d.missed(hookEvent, input, out, err)
		return 0
	}
	if err != nil {
		d.unread(hookEvent, hookEvent != "PostToolUse", out, "", cwd, "no answer from wispd: "+err.Error(), "")
		return 0
	}
	task = ans.Task
	res := taskhook.Run(hookEvent, routerAnswer(ans), input, d.run)
	// The answer first: whatever happens while recording can't lose it.
	_, _ = out.Write(res.Stdout)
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

// writeOnce is the router's stdout, which says whether an answer was
// written to it.
type writeOnce struct {
	w     io.Writer
	wrote bool
}

func (o *writeOnce) Write(b []byte) (int, error) {
	if len(b) > 0 {
		o.wrote = true
	}
	return o.w.Write(b)
}

// callError is an error about the call that holds none of it: what is
// wrong, and the call's length. hook.log and the router_error event,
// which is kept for good, get it.
func callError(kind string, input []byte) string {
	return fmt.Sprintf("%s (%d bytes)", kind, len(input))
}

// routerInput is what _hook sends wispd of a call: what names it for the
// calls in flight (toolCall: its tool, conversation, tool_use_id,
// subagent, fingerprint, whether its job runs on, and its timeout), its
// cwd, and, for a call a repo may be about (permissions.MayTarget), its
// tool_input whole, which wispd's rules read. Never the rest of Claude's
// input (F15), nor the input of any other call. Its error holds none of
// the call.
func routerInput(hookEvent string, input []byte) (json.RawMessage, error) {
	call, err := toolCall(input)
	if err != nil {
		return nil, err
	}
	if !permissions.MayTarget(hookEvent, input) {
		return json.Marshal(call)
	}
	var in struct {
		Input json.RawMessage `json:"tool_input,omitempty"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil, errors.New("reading the call")
	}
	return json.Marshal(struct {
		wire.RouterToolCall
		ToolInput json.RawMessage `json:"tool_input,omitempty"`
	}{call, in.Input})
}

// toolCall is what names a call for wispd's calls in flight
// (wire.RouterToolCall), read from Claude's input: its fingerprint and
// whether its job runs on are worked out here (claude.Fingerprint,
// claude.Background), so neither its input nor its result leaves the
// router. Its error holds none of the call.
func toolCall(input []byte) (wire.RouterToolCall, error) {
	var in struct {
		wire.RouterToolCall
		Input    json.RawMessage `json:"tool_input,omitempty"`
		Response json.RawMessage `json:"tool_response,omitempty"`
	}
	if json.Unmarshal(input, &in) != nil {
		return wire.RouterToolCall{}, errors.New("reading the call")
	}
	call := in.RouterToolCall
	call.ToolInput = wire.RouterToolInput{}
	var timeout struct {
		Timeout json.RawMessage `json:"timeout,omitempty"`
	}
	if json.Unmarshal(in.Input, &timeout) == nil {
		call.ToolInput.Timeout = timeout.Timeout
	}
	call.Fingerprint = claude.Fingerprint(call.ToolName, in.Input)
	call.Background = claude.Background(call.ToolName, in.Input, in.Response)
	return call, nil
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
// input. It spools what names the call (toolCall), never its command, its
// input or its result, for wispd to apply before it serves, and kicks
// launchd: wispd's calls in flight need it (Decision 37, the 7b.40
// ruling). PostToolUse runs no repo hook. PreToolUse asks you when a repo
// may be about the call, whose rules weren't read, or when the call
// couldn't be spooled, so wispd would never hear it; a call no repo can
// be about otherwise goes through, as it did before wispd was asked. The
// ask is no approval: a spooled call counts as approved only once a
// PermissionRequest that matches it comes.
func (d hookRouterDeps) missed(hookEvent string, input []byte, stdout io.Writer, why error) {
	call, _ := toolCall(input) // input is JSON: what doesn't fit is left out
	env, err := d.envelope(hookEvent, call)
	if err == nil {
		err = d.reach.put(env)
	}
	spooled := "spooled the call"
	if err != nil {
		logErr("spooling "+hookEvent, err)
		spooled = "couldn't spool the call"
		if hookEvent == "PreToolUse" {
			// A wispd that answers by now marks its agents unsure.
			d.post(wire.EventRouterError, wire.RouterFailed{Event: hookEvent, Error: "wispd missed the call, and it couldn't be spooled", Cwd: call.Cwd})
		}
	}
	switch {
	case hookEvent == "PostToolUse":
		logHook(fmt.Sprintf("%s: wispd didn't answer (%v); %s and ran no repo hook", hookEvent, why, spooled), "")
	case permissions.MayTarget(hookEvent, input) || err != nil:
		_, _ = io.WriteString(stdout, routerAsk)
		logHook(fmt.Sprintf("%s: wispd didn't answer (%v); asked you and %s", hookEvent, why, spooled), "")
	default:
		logHook(fmt.Sprintf("%s: wispd didn't answer (%v); %s", hookEvent, why, spooled), "")
	}
}

// unread answers a call whose repos' rules weren't read, for a router
// error of its own or a call wispd refused or answered with what this
// build can't read. Nothing is kicked or spooled, and no repo hook runs.
// When ask is set (PreToolUse, with no answer written yet) it asks you;
// otherwise the call goes through. Either is a router error (report).
func (d hookRouterDeps) unread(hookEvent string, ask bool, stdout io.Writer, task, cwd, msg, more string) {
	if !ask {
		d.report(hookEvent, task, cwd, msg, more, "let the call through")
		return
	}
	_, _ = io.WriteString(stdout, routerAsk)
	d.report(hookEvent, task, cwd, msg, more, "asked you")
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
	if json.Unmarshal(input, &in) != nil {
		// The blocks still post, without the tool. The error would quote
		// the call.
		logHook(hookEvent+": "+callError("the blocked call's tool_name isn't a string", input), "")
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
