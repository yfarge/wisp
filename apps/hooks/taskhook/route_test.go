package taskhook

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/claude"
)

// The routing tests, which decide with permissions and run with Run, are
// command's (hook_route_test.go): taskhook may import nothing of wisp's.
// These are Run's own, on answers written by hand.

type ran struct {
	command, dir string
	args         []string
	stdin        []byte
	timeout      time.Duration
}

// runner records each hook it runs; a hook's result comes from results by
// command (exit 0 by default).
type runner struct {
	results map[string]struct {
		exit           int
		stdout, stderr string
	}
	runs []ran
}

func (f *runner) run(command string, args []string, dir string, stdin []byte, timeout time.Duration) (int, []byte, []byte) {
	f.runs = append(f.runs, ran{command, dir, args, stdin, timeout})
	r := f.results[command]
	return r.exit, []byte(r.stdout), []byte(r.stderr)
}

func bashCall(command, cwd string) []byte {
	b, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}, "cwd": cwd})
	return b
}

// Run runs each repo's hooks from the answer in its folder, with the
// call's own input, its placeholders filled and Claude Code's timeouts.
func TestRunRunsTheAnswersHooksInTheirRepo(t *testing.T) {
	f := &runner{}
	a := Answer{Repos: []Repo{{Name: "backend", Dir: "/tasks/feat/backend", Hooks: json.RawMessage(`[
		{"type": "command", "command": "${CLAUDE_PROJECT_DIR}/fmt.sh"},
		{"command": "lint", "args": ["${CLAUDE_PROJECT_DIR}/x"], "timeout": 5}]`)}}}
	in := bashCall("go build", "/tasks/feat/backend")
	if res := Run("PostToolUse", a, in, f.run); res.Exit != 0 || len(res.Stdout) != 0 {
		t.Errorf("Run = %+v, want 0 and nothing", res)
	}
	want := []ran{
		{command: "/tasks/feat/backend/fmt.sh", dir: "/tasks/feat/backend", stdin: in, timeout: DefaultTimeout},
		{command: "lint", dir: "/tasks/feat/backend", args: []string{"/tasks/feat/backend/x"}, stdin: in, timeout: 5 * time.Second},
	}
	if !reflect.DeepEqual(f.runs, want) {
		t.Errorf("ran %+v, want %+v", f.runs, want)
	}
}

// A repo whose settings wispd couldn't read blocks the call, naming the
// file: its guardrails can't be checked.
func TestRunBlocksOnARepoWhoseSettingsCantBeRead(t *testing.T) {
	f := &runner{}
	a := Answer{Repos: []Repo{{Name: "backend", Dir: "/tasks/feat/backend", Error: "permission denied"}}}
	res := Run("PreToolUse", a, bashCall("make", "/tasks/feat/backend"), f.run)
	if res.Exit != 2 || string(res.Stderr) != "backend: can't read .claude/settings.json: permission denied" {
		t.Errorf("Exit = %d, Stderr = %q; want 2 naming backend's settings", res.Exit, res.Stderr)
	}
	if want := []Block{{Repo: "backend", Hook: claude.SettingsFile, Target: "make"}}; !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// Hooks that can't be read can't be run, so they block too.
	a = Answer{Repos: []Repo{{Name: "backend", Dir: "/tasks/feat/backend", Hooks: json.RawMessage(`{"not": "a list"}`)}}}
	if res := Run("PreToolUse", a, bashCall("make", "/tasks/feat/backend"), f.run); res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: ") {
		t.Errorf("hooks that aren't a list: Exit = %d, Stderr = %q; want 2 from backend", res.Exit, res.Stderr)
	}
	if len(f.runs) != 0 {
		t.Errorf("ran %+v, want nothing", f.runs)
	}
}

// The repos' rules combine as they always have: any deny denies, and is
// a block naming its rule.
func TestRunCombinesTheReposRules(t *testing.T) {
	a := Answer{Repos: []Repo{
		{Name: "backend", Dir: "/tasks/feat/backend", Decision: "deny", Rule: "permissions.deny: Bash(rm *)"},
		{Name: "tools", Dir: "/tasks/feat/tools", Decision: "allow", Rule: "permissions.allow: Bash(rm tmp/*)"},
	}}
	res := Run("PreToolUse", a, bashCall("rm tmp/a backend/x", "/tasks/feat"), (&runner{}).run)
	want := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"backend: permissions.deny: Bash(rm *)"}}`
	if res.Exit != 0 || string(res.Stdout) != want {
		t.Errorf("Run = %d %s, want 0 and %s", res.Exit, res.Stdout, want)
	}
	if want := []Block{{Repo: "backend", Hook: "permissions.deny: Bash(rm *)", Target: "rm tmp/a backend/x"}}; !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// An allow needs every repo's.
	a.Repos[0].Decision, a.Repos[0].Rule = "", ""
	if res := Run("PreToolUse", a, bashCall("rm tmp/a backend/x", "/tasks/feat"), (&runner{}).run); len(res.Stdout) != 0 {
		t.Errorf("one allow of two: stdout %s, want nothing", res.Stdout)
	}
	// Rules are PreToolUse's.
	a.Repos[0].Decision = "deny"
	if res := Run("PostToolUse", a, bashCall("rm x", "/tasks/feat"), (&runner{}).run); len(res.Stdout) != 0 || len(res.Blocks) != 0 {
		t.Errorf("PostToolUse: %+v, want nothing", res)
	}
}

// An answer with no repo, or input that isn't JSON, answers nothing.
func TestRunWithNoRepoAnswersNothing(t *testing.T) {
	f := &runner{}
	if res := Run("PreToolUse", Answer{}, bashCall("make", "/tasks/feat"), f.run); !reflect.DeepEqual(res, Result{}) {
		t.Errorf("no repos: Run = %+v, want nothing", res)
	}
	a := Answer{Repos: []Repo{{Name: "backend", Dir: "/b", Hooks: json.RawMessage(`[{"command": "x"}]`)}}}
	if res := Run("PreToolUse", a, []byte("not json"), f.run); !reflect.DeepEqual(res, Result{}) || len(f.runs) != 0 {
		t.Errorf("bad input: Run = %+v, ran %v; want nothing", res, f.runs)
	}
}
