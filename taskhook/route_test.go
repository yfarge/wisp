package taskhook

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A task folder tasks/feat with backend and frontend worktrees, as the
// paths Route is given; nothing on disk.
const taskDir = "/tasks/feat"

var featRepos = []RepoDir{
	{Name: "backend", Dir: "/tasks/feat/backend"},
	{Name: "frontend", Dir: "/tasks/feat/frontend"},
}

func names(rs []RepoDir) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Name)
	}
	return out
}

func call(tool string, input map[string]any, cwd string) map[string]any {
	return map[string]any{"tool_name": tool, "tool_input": input, "cwd": cwd, "hook_event_name": "PreToolUse"}
}

func TestTargetsAFileToolByItsPath(t *testing.T) {
	got := Targets(call("Edit", map[string]any{"file_path": "/tasks/feat/frontend/src/a.ts"}, taskDir), featRepos)
	if want := []string{"frontend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Targets = %v, want %v", names(got), want)
	}
	got = Targets(call("NotebookEdit", map[string]any{"notebook_path": "/tasks/feat/backend/nb.ipynb"}, taskDir), featRepos)
	if want := []string{"backend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("NotebookEdit: Targets = %v, want %v", names(got), want)
	}
	got = Targets(call("Grep", map[string]any{"pattern": "x", "path": "backend/lib"}, taskDir), featRepos)
	if want := []string{"backend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Grep with a relative path: Targets = %v, want %v", names(got), want)
	}
	// Grep searches cwd when it's given no path.
	got = Targets(call("Grep", map[string]any{"pattern": "x"}, "/tasks/feat/frontend"), featRepos)
	if want := []string{"frontend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Grep without a path: Targets = %v, want %v", names(got), want)
	}
	if got := Targets(call("Grep", map[string]any{"pattern": "x"}, taskDir), featRepos); len(got) != 0 {
		t.Errorf("Grep over the task folder: Targets = %v, want none", names(got))
	}
	if got := Targets(call("Read", map[string]any{"file_path": "/tasks/feat/BRIEF.md"}, taskDir), featRepos); len(got) != 0 {
		t.Errorf("a file in the task folder: Targets = %v, want none", names(got))
	}
	// backend2 isn't inside backend.
	if got := Targets(call("Read", map[string]any{"file_path": "/tasks/feat/backend2/a"}, taskDir), featRepos); len(got) != 0 {
		t.Errorf("a sibling folder: Targets = %v, want none", names(got))
	}
}

func TestTargetsBashByItsCwd(t *testing.T) {
	// The command names frontend, but cwd says where it runs.
	got := Targets(call("Bash", map[string]any{"command": "ls ../frontend"}, "/tasks/feat/backend/lib"), featRepos)
	if want := []string{"backend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Targets = %v, want %v", names(got), want)
	}
}

// A command run in one repo that works in another runs both repos'
// hooks: the repos it names as a path (from cwd, or after a cd) join
// cwd's.
func TestTargetsBashFromARepoAddsTheReposItNamesAsAPath(t *testing.T) {
	cases := map[string][]string{
		"cd ../backend && echo 'select 1' | ./scripts/db_shell.sh": {"frontend", "backend"},
		"../backend/scripts/db_shell_write.sh":                     {"frontend", "backend"},
		"/tasks/feat/backend/scripts/db_shell_write.sh":            {"frontend", "backend"},
		"cat /tasks/feat/backend/go.mod":                                         {"frontend", "backend"},
		"pushd .. && ls backend/lib":                                             {"frontend", "backend"},
		"pnpm test":                                                              {"frontend"},
		"echo ../backendish backend":                                             {"frontend"},
		"ls ../backend2 /tasks/feat/backends/x":                                  {"frontend"},
		"cat ~/work/backend/scripts/db_shell_write.sh":             {"frontend"},
	}
	for cmd, want := range cases {
		got := names(Targets(call("Bash", map[string]any{"command": cmd}, "/tasks/feat/frontend"), featRepos))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: Targets = %v, want %v", cmd, got, want)
		}
	}
}

func TestTargetsBashFromTheTaskFolderByNamedFolders(t *testing.T) {
	cases := map[string][]string{
		"git -C backend status && cd frontend":     {"backend", "frontend"},
		"cd frontend && pnpm test":                 {"frontend"},
		"cat ./backend/go.mod":                     {"backend"},
		`grep -r "x" 'frontend/src'`:               {"frontend"},
		"go test ./...;(cd backend; make)":         {"backend"},
		"diff --from-file=backend/a frontend/a":    {"backend", "frontend"},
		"cat /tasks/feat/frontend/package.json":    {"frontend"},
		"cd backend && ./scripts/db_shell.sh":     {"backend"},
		"ls":                                       nil,
		"ls backend2 src/backend ../backend":       nil,
		"echo hi > notes.txt && git -C . status":   nil,
		"cd /elsewhere/backend && cat backendless": nil,
	}
	for cmd, want := range cases {
		got := names(Targets(call("Bash", map[string]any{"command": cmd}, taskDir), featRepos))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: Targets = %v, want %v", cmd, got, want)
		}
	}
}

func TestTargetsNothingForAnMCPTool(t *testing.T) {
	in := call("mcp__files__read", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, "/tasks/feat/backend")
	if got := Targets(in, featRepos); len(got) != 0 {
		t.Errorf("Targets = %v, want none", names(got))
	}
	in = call("WebFetch", map[string]any{"url": "https://example.com"}, "/tasks/feat/backend")
	if got := Targets(in, featRepos); len(got) != 0 {
		t.Errorf("WebFetch: Targets = %v, want none", names(got))
	}
}

// backendSettings is a repo whose Edit and Write hook refuses the call.
const backendSettings = `{"hooks": {
  "PreToolUse": [{"matcher": "Write|Edit", "hooks": [{"type": "command", "command": "no-casting.sh", "timeout": 5}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "prompt-hook.sh"}]}]
}}`

type ran struct {
	command, dir string
	args         []string
	stdin        []byte
	timeout      time.Duration
}

// fakeRepos reads settings from a map by dir and records each hook run;
// a hook's result comes from results by command (exit 0 by default).
type fakeRepos struct {
	settings map[string]string
	results  map[string]struct {
		exit           int
		stdout, stderr string
	}
	read []string
	runs []ran
}

func (f *fakeRepos) readSettings(dir string) ([]byte, error) {
	f.read = append(f.read, dir)
	s, ok := f.settings[dir]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s), nil
}

func (f *fakeRepos) run(command string, args []string, dir string, stdin []byte, timeout time.Duration) (int, []byte, []byte) {
	f.runs = append(f.runs, ran{command, dir, args, stdin, timeout})
	r := f.results[command]
	return r.exit, []byte(r.stdout), []byte(r.stderr)
}

func blockingBackend() *fakeRepos {
	return &fakeRepos{
		settings: map[string]string{"/tasks/feat/backend": backendSettings},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{"no-casting.sh": {exit: 2, stderr: "no casting\n"}},
	}
}

func input(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRouteRunsOnlyTheTargetReposHooks(t *testing.T) {
	f := blockingBackend()
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/frontend/a.ts"}, taskDir))
	res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 0 {
		t.Errorf("Exit = %d, stderr %q; want 0", res.Exit, res.Stderr)
	}
	for _, r := range f.runs {
		if r.dir == "/tasks/feat/backend" {
			t.Errorf("ran backend's hook %q for an edit in frontend", r.command)
		}
	}
	for _, d := range f.read {
		if d == "/tasks/feat/backend" {
			t.Error("read backend's settings for an edit in frontend")
		}
	}
}

func TestRouteBlocksWithTheReposMessage(t *testing.T) {
	f := blockingBackend()
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 {
		t.Fatalf("Exit = %d, want 2", res.Exit)
	}
	if string(res.Stderr) != "backend: no casting" {
		t.Errorf("Stderr = %q, want %q", res.Stderr, "backend: no casting")
	}
	want := []Block{{Repo: "backend", Hook: "no-casting.sh", Target: "/tasks/feat/backend/a.go"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// A matcher is a whole tool name: Read isn't Edit.
	f = blockingBackend()
	in = input(t, call("Read", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	if res := Route("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 || len(f.runs) != 0 {
		t.Errorf("Read: Exit = %d, ran %v; want 0 and nothing run", res.Exit, f.runs)
	}
}

func TestRouteRunsHooksInTheirRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PostToolUse": [
		{"matcher": "*", "hooks": [{"type": "command", "command": "fmt.sh"}]},
		{"hooks": [{"type": "command", "command": "lint.sh", "timeout": 5}]}
	]}}`}}
	in := input(t, call("Bash", map[string]any{"command": "go build"}, "/tasks/feat/backend"))
	Route("PostToolUse", in, featRepos, f.readSettings, f.run)
	if len(f.runs) != 2 {
		t.Fatalf("ran %+v, want fmt.sh and lint.sh", f.runs)
	}
	for _, r := range f.runs {
		if r.dir != "/tasks/feat/backend" {
			t.Errorf("%s ran in %s, want backend's folder", r.command, r.dir)
		}
		if string(r.stdin) != string(in) {
			t.Errorf("%s got stdin %s, want the call's input", r.command, r.stdin)
		}
	}
	if f.runs[0].timeout != 600*time.Second || f.runs[1].timeout != 5*time.Second {
		t.Errorf("timeouts = %v, %v; want Claude Code's 600s default and the hook's 5s", f.runs[0].timeout, f.runs[1].timeout)
	}
}

func TestRouteDropsSessionLevelHooks(t *testing.T) {
	f := blockingBackend()
	in := input(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hi", "cwd": "/tasks/feat/backend"})
	res := Route("UserPromptSubmit", in, featRepos, f.readSettings, f.run)
	if res.Exit != 0 || len(f.runs) != 0 || len(f.read) != 0 {
		t.Errorf("Exit = %d, ran %v, read %v; want 0 and nothing", res.Exit, f.runs, f.read)
	}
}

func TestRouteWithNoRepoReadsNothing(t *testing.T) {
	never := func(dir string) ([]byte, error) {
		t.Errorf("read the settings of %s", dir)
		return nil, nil
	}
	noRun := func(command string, _ []string, dir string, _ []byte, _ time.Duration) (int, []byte, []byte) {
		t.Errorf("ran %s in %s", command, dir)
		return 0, nil, nil
	}
	for _, in := range []map[string]any{
		call("Bash", map[string]any{"command": "ls"}, taskDir),
		call("mcp__linear__save_issue", map[string]any{"title": "x"}, "/tasks/feat/backend"),
		call("Read", map[string]any{"file_path": "/tasks/feat/BRIEF.md"}, taskDir),
	} {
		if res := Route("PreToolUse", input(t, in), featRepos, never, noRun); res.Exit != 0 || len(res.Stdout) != 0 {
			t.Errorf("%v: Exit = %d, stdout %s; want 0 and nothing", in["tool_name"], res.Exit, res.Stdout)
		}
	}
	if res := Route("PreToolUse", []byte("not json"), featRepos, never, noRun); res.Exit != 0 {
		t.Errorf("bad input: Exit = %d, want 0", res.Exit)
	}
}

func TestRouteMatchesAPathThroughASymlinkedTasksDir(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	for _, d := range []string{"feat/backend/lib", "feat/frontend"} {
		if err := os.MkdirAll(filepath.Join(real, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "tasks")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// wisp recorded the worktrees through the link; Claude Code reports
	// real paths, and a Write names a file that isn't there yet.
	repos := []RepoDir{
		{Name: "backend", Dir: filepath.Join(link, "feat/backend")},
		{Name: "frontend", Dir: filepath.Join(link, "feat/frontend")},
	}
	f := &fakeRepos{
		settings: map[string]string{repos[0].Dir: backendSettings},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{"no-casting.sh": {exit: 2, stderr: "no casting"}},
	}
	in := input(t, call("Write", map[string]any{"file_path": filepath.Join(real, "feat/backend/lib/new/a.go")}, filepath.Join(real, "feat")))
	if res := Route("PreToolUse", in, repos, f.readSettings, f.run); res.Exit != 2 {
		t.Errorf("Write through the real path: Exit = %d, want 2", res.Exit)
	}
	// And the other way round: recorded by the real path, called through the link.
	repos[0].Dir, repos[1].Dir = filepath.Join(real, "feat/backend"), filepath.Join(real, "feat/frontend")
	got := Targets(call("Bash", map[string]any{"command": "make"}, filepath.Join(link, "feat/backend/lib")), repos)
	if want := []string{"backend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Bash through the link: Targets = %v, want %v", names(got), want)
	}
	got = Targets(call("Bash", map[string]any{"command": "git -C frontend status"}, filepath.Join(link, "feat")), repos)
	if want := []string{"frontend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Bash from the task folder through the link: Targets = %v, want %v", names(got), want)
	}
}

func TestRouteCombinesDecisionsAcrossRepos(t *testing.T) {
	decide := func(decision, reason, context string) string {
		b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PreToolUse", "permissionDecision": decision,
			"permissionDecisionReason": reason, "additionalContext": context,
		}})
		return string(b)
	}
	f := &fakeRepos{
		settings: map[string]string{
			"/tasks/feat/backend":  `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "b-allow"}, {"type": "command", "command": "b-ask"}]}]}}`,
			"/tasks/feat/frontend": `{"hooks": {"PreToolUse": [{"matcher": "", "hooks": [{"type": "command", "command": "f-deny"}, {"type": "command", "command": "f-fails"}]}]}}`,
		},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{
			"b-allow": {stdout: decide("allow", "fine", "backend uses go")},
			"b-ask":   {stdout: decide("ask", "check", "")},
			"f-deny":  {stdout: decide("deny", "not here", "frontend uses pnpm")},
			"f-fails": {exit: 1, stderr: "oops"},
		},
	}
	in := input(t, call("Bash", map[string]any{"command": "make -C backend && cd frontend"}, taskDir))
	res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 0 {
		t.Fatalf("Exit = %d, want 0 (a JSON deny)", res.Exit)
	}
	var out struct {
		H struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
			Context  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(res.Stdout, &out); err != nil {
		t.Fatalf("stdout isn't JSON: %v\n%s", err, res.Stdout)
	}
	if out.H.Event != "PreToolUse" || out.H.Decision != "deny" || out.H.Reason != "frontend: not here" {
		t.Errorf("hookSpecificOutput = %+v, want frontend's deny", out.H)
	}
	if out.H.Context != "backend uses go\nfrontend uses pnpm" {
		t.Errorf("additionalContext = %q", out.H.Context)
	}
	if want := []Block{{Repo: "frontend", Hook: "f-deny", Target: "make -C backend && cd frontend"}}; !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
}

func TestRouteFirstBlockWinsAndStopsPreToolUse(t *testing.T) {
	f := &fakeRepos{
		settings: map[string]string{
			"/tasks/feat/backend":  `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "b-block"}]}]}}`,
			"/tasks/feat/frontend": `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "f-block"}]}]}}`,
		},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{"b-block": {exit: 2, stderr: "backend says no"}, "f-block": {exit: 2, stderr: "frontend says no"}},
	}
	in := input(t, call("Bash", map[string]any{"command": "ls backend frontend"}, taskDir))
	res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 || string(res.Stderr) != "backend: backend says no" || len(f.runs) != 1 {
		t.Errorf("Exit = %d, Stderr = %q, ran %d; want 2, backend's message, one hook", res.Exit, res.Stderr, len(f.runs))
	}
}

func TestRouteTreatsADecisionToBlockAsABlock(t *testing.T) {
	f := &fakeRepos{
		settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PostToolUse": [{"hooks": [{"type": "command", "command": "lint"}]}]}}`},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{"lint": {stdout: `{"decision": "block", "reason": "lint failed"}`}},
	}
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	res := Route("PostToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 || !strings.Contains(string(res.Stderr), "backend: lint failed") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 and backend's reason", res.Exit, res.Stderr)
	}
}

func TestRouteSkipsARepoWithNoSettings(t *testing.T) {
	f := &fakeRepos{}
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	if res := Route("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 || len(res.Stdout) != 0 {
		t.Errorf("Exit = %d, stdout %s; want 0 and nothing", res.Exit, res.Stdout)
	}
}

func TestMatchersFollowClaudeCode(t *testing.T) {
	cases := []struct {
		matcher, tool string
		want          bool
	}{
		{"Edit|Write", "Edit", true},
		{"Edit|Write", "Write", true},
		{"Edit|Write", "MultiEdit", false},
		{"Edit, Write", "Edit", true},
		{"Edit, Write", "Write", true},
		{"Edit | Write", "Write", true},
		{"Edit | Write", "Read", false},
		{"Edit.*", "NotebookEdit", true},
		{"Edit.*", "MultiEdit", true},
		{"Edit.*", "Edit", true},
		{"Edit.*", "Read", false},
		{"^Notebook", "NotebookEdit", true},
		{"^Notebook", "Read", false},
		{"mcp__.*", "mcp__linear__save_issue", true},
		{"mcp__.*", "Bash", false},
		{"Bash", "Bash", true},
		{"Bash", "BashOutput", false},
		{"*", "Anything", true},
		{"", "Anything", true},
		{"Edit(", "Edit(", true}, // not a valid regex: the name itself
		{"Edit(", "Edit", false},
	}
	for _, c := range cases {
		if got := matches(c.matcher, c.tool); got != c.want {
			t.Errorf("matches(%q, %q) = %v, want %v", c.matcher, c.tool, got, c.want)
		}
	}
}

// decision reads the permissionDecision and its reason from a result.
func decision(t *testing.T, res Result) (string, string) {
	t.Helper()
	if len(res.Stdout) == 0 {
		return "", ""
	}
	var out struct {
		H struct {
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(res.Stdout, &out); err != nil {
		t.Fatalf("stdout isn't JSON: %v\n%s", err, res.Stdout)
	}
	return out.H.Decision, out.H.Reason
}

func TestRouteAllowsByTheTargetReposRules(t *testing.T) {
	repos := []RepoDir{
		{Name: "backend", Dir: "/tasks/feat/backend"},
		{Name: "tools", Dir: "/tasks/feat/tools"},
	}
	f := &fakeRepos{settings: map[string]string{
		"/tasks/feat/backend":    `{"permissions": {"allow": ["Bash(pnpm test:*)"], "deny": ["Bash(rm *)"]}}`,
		"/tasks/feat/tools": `{"permissions": {"allow": ["Bash(sqlfluff lint:*)", "Bash(rm tmp/*)"]}}`,
	}}
	route := func(command, cwd string) Result {
		t.Helper()
		return Route("PreToolUse", input(t, call("Bash", map[string]any{"command": command}, cwd)), repos, f.readSettings, f.run)
	}

	res := route("sqlfluff lint x", "/tasks/feat/tools")
	if d, reason := decision(t, res); d != "allow" || !strings.HasPrefix(reason, "tools: ") {
		t.Errorf("in tools: decision %q (%q), want allow from tools", d, reason)
	}
	if res := route("sqlfluff lint x", "/tasks/feat/backend"); res.Exit != 0 || len(res.Stdout) != 0 {
		t.Errorf("in backend: Exit %d, stdout %s; want no decision", res.Exit, res.Stdout)
	}
	// From the task folder, every repo it names must allow it.
	if d, _ := decision(t, route("cd tools && sqlfluff lint x", "/tasks/feat")); d != "allow" {
		t.Errorf("cd tools: decision %q, want allow", d)
	}
	if d, _ := decision(t, route("sqlfluff lint tools/x backend/y", "/tasks/feat")); d != "" {
		t.Errorf("naming both: decision %q, want none", d)
	}
	// Any repo's deny denies it, and is a block.
	res = route("rm tmp/a tools/tmp/b backend/x", "/tasks/feat")
	if d, reason := decision(t, res); d != "deny" || !strings.Contains(reason, "backend: ") || !strings.Contains(reason, "Bash(rm *)") {
		t.Errorf("rm: decision %q (%q), want backend's deny naming its rule", d, reason)
	}
	want := []Block{{Repo: "backend", Hook: "permissions.deny: Bash(rm *)", Target: "rm tmp/a tools/tmp/b backend/x"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// Rules are for PreToolUse only.
	in := input(t, call("Bash", map[string]any{"command": "sqlfluff lint x"}, "/tasks/feat/tools"))
	if res := Route("PostToolUse", in, repos, f.readSettings, f.run); len(res.Stdout) != 0 {
		t.Errorf("PostToolUse: stdout %s, want nothing", res.Stdout)
	}
}

func TestRouteCombinesAHooksDecisionWithTheRules(t *testing.T) {
	answer := func(d string) string {
		return `{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "` + d + `"}}`
	}
	cases := []struct {
		hook, allow, deny, ask, want string
	}{
		{hook: "allow", deny: "Bash(make *)", want: "deny"}, // a rule's deny beats a hook's allow
		{hook: "deny", allow: "Bash(make *)", want: "deny"},
		{hook: "allow", ask: "Bash(make *)", want: "ask"},
		{hook: "allow", want: "allow"},
		{hook: "ask", allow: "Bash(make *)", want: "ask"},
		{allow: "Bash(make *)", want: "allow"},
	}
	for _, c := range cases {
		perms := map[string][]string{"allow": {}, "deny": {}, "ask": {}}
		for k, r := range map[string]string{"allow": c.allow, "deny": c.deny, "ask": c.ask} {
			if r != "" {
				perms[k] = []string{r}
			}
		}
		p, _ := json.Marshal(perms)
		hooks := ""
		if c.hook != "" {
			hooks = `"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "decide"}]}]}, `
		}
		f := &fakeRepos{
			settings: map[string]string{"/tasks/feat/backend": `{` + hooks + `"permissions": ` + string(p) + `}`},
			results: map[string]struct {
				exit           int
				stdout, stderr string
			}{"decide": {stdout: answer(c.hook)}},
		}
		in := input(t, call("Bash", map[string]any{"command": "make x"}, "/tasks/feat/backend"))
		if d, _ := decision(t, Route("PreToolUse", in, featRepos, f.readSettings, f.run)); d != c.want {
			t.Errorf("%+v: decision %q, want %q", c, d, c.want)
		}
	}
}

func TestUnreadableRepoSettingsBlockThatRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {`}}
	edit := func(path string) []byte {
		return input(t, call("Edit", map[string]any{"file_path": path}, taskDir))
	}
	res := Route("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, f.readSettings, f.run)
	if res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: can't read .claude/settings.json: ") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 naming backend's settings", res.Exit, res.Stderr)
	}
	want := []Block{{Repo: "backend", Hook: ".claude/settings.json", Target: "/tasks/feat/backend/a.go"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	if res := Route("PreToolUse", edit("/tasks/feat/frontend/a.ts"), featRepos, f.readSettings, f.run); res.Exit != 0 {
		t.Errorf("frontend: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
	// A file it can't read at all blocks too.
	unreadable := func(dir string) ([]byte, error) { return nil, fs.ErrPermission }
	if res := Route("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, unreadable, f.run); res.Exit != 2 {
		t.Errorf("unreadable: Exit = %d, want 2", res.Exit)
	}
	// An empty file is no settings.
	f.settings["/tasks/feat/backend"] = " \n"
	if res := Route("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, f.readSettings, f.run); res.Exit != 0 {
		t.Errorf("empty: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
}

func TestRouteBlocksWhenAHookThatMustNotFailFails(t *testing.T) {
	settings := func(onFailure string) string {
		return `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "guard", "onFailure": "` + onFailure + `"}]}]}}`
	}
	for _, c := range []struct {
		onFailure      string
		exit           int
		stdout, stderr string
		blocks         bool
	}{
		{"block", 1, "", "guard.sh: not found", true},
		{"block", 1, `{"hookSpecificOutput": {"permissionDecision": "allow"}}`, "", true}, // the exit counts, not the JSON
		{"block", 0, `{"hookSpecificOutput": `, "", true},                                 // output that can't be parsed
		{"block", 0, "plain text", "", false},
		{"block", 0, "", "", false},
		{"continue", 1, "", "oops", false},
		{"", 1, "", "oops", false},
	} {
		f := &fakeRepos{
			settings: map[string]string{"/tasks/feat/backend": settings(c.onFailure)},
			results: map[string]struct {
				exit           int
				stdout, stderr string
			}{"guard": {exit: c.exit, stdout: c.stdout, stderr: c.stderr}},
		}
		in := input(t, call("Bash", map[string]any{"command": "make"}, "/tasks/feat/backend"))
		res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
		if blocked := res.Exit == 2; blocked != c.blocks {
			t.Errorf("%+v: Exit = %d (%q), want blocked %v", c, res.Exit, res.Stderr, c.blocks)
			continue
		}
		if c.blocks {
			if !strings.HasPrefix(string(res.Stderr), "backend: ") || !strings.Contains(string(res.Stderr), `onFailure is "block"`) || !strings.Contains(string(res.Stderr), c.stderr) {
				t.Errorf("%+v: Stderr = %q, want backend's failure", c, res.Stderr)
			}
			if want := []Block{{Repo: "backend", Hook: "guard", Target: "make"}}; !reflect.DeepEqual(res.Blocks, want) {
				t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
			}
		}
	}
}

// I5: a hook in exec form runs its command with its args, no shell.
func TestRouteRunsAnExecFormHook(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PreToolUse": [{"matcher": "Bash",
		"hooks": [{"type": "command", "command": "${CLAUDE_PROJECT_DIR}/bin/guard", "args": ["${CLAUDE_PROJECT_DIR}/check.js", "--it's $HOME"]},
		          {"type": "command", "command": "plain.sh"},
		          {"type": "command", "command": "noargs", "args": []}]}]}}`}}
	in := input(t, call("Bash", map[string]any{"command": "make"}, "/tasks/feat/backend"))
	Route("PreToolUse", in, featRepos, f.readSettings, f.run)
	if len(f.runs) != 3 {
		t.Fatalf("ran %+v, want three hooks", f.runs)
	}
	if r := f.runs[0]; r.command != "/tasks/feat/backend/bin/guard" || !reflect.DeepEqual(r.args, []string{"/tasks/feat/backend/check.js", "--it's $HOME"}) {
		t.Errorf("exec form ran %q %q, want the placeholders filled and the rest as written", r.command, r.args)
	}
	if r := f.runs[1]; r.args != nil {
		t.Errorf("shell form ran with args %q, want none (sh -c)", r.args)
	}
	if r := f.runs[2]; r.args == nil || len(r.args) != 0 {
		t.Errorf("exec form with no args ran with %#v, want an empty argument list", r.args)
	}
}

// I5: a hook the router can't run (http, mcp_tool, prompt, agent)
// blocks the repo's calls it would have checked.
func TestRouteBlocksOnAHookItCantRun(t *testing.T) {
	for _, typ := range []string{"http", "mcp_tool", "prompt", "agent"} {
		f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PreToolUse": [{"matcher": "Edit",
			"hooks": [{"type": "` + typ + `", "url": "http://x", "prompt": "p"}]}]}}`}}
		in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
		res := Route("PreToolUse", in, featRepos, f.readSettings, f.run)
		if res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: wisp can't run its "+typ+" hook") {
			t.Errorf("%s: Exit = %d, Stderr = %q; want 2 naming backend's %s hook", typ, res.Exit, res.Stderr, typ)
		}
		if want := []Block{{Repo: "backend", Hook: typ + " hook", Target: "/tasks/feat/backend/a.go"}}; !reflect.DeepEqual(res.Blocks, want) {
			t.Errorf("%s: Blocks = %+v, want %+v", typ, res.Blocks, want)
		}
		if len(res.Log) != 1 || !strings.Contains(res.Log[0], typ) {
			t.Errorf("%s: Log = %q, want a line naming the hook", typ, res.Log)
		}
		// A call its matcher doesn't take isn't blocked.
		in = input(t, call("Read", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
		if res := Route("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 {
			t.Errorf("%s: a Read: Exit = %d, want 0", typ, res.Exit)
		}
	}
}
