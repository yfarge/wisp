package command

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-repo/permissions"
	"wisp/lib/wire"
	"wisp/taskhook"
)

// These are the router's routing tests, as taskhook's were before wispd
// decided: each call is decided as wispd decides it (permissions.Route,
// on the fields _hook sends), crosses the wire as wispd's answer, and is
// run as _hook runs it (taskhook.Run). Their results are the in-process
// router's, byte for byte.

// routed routes one call as wispd and _hook do between them: wispd builds
// its answer's repos with wire.NewRouterRepo, as here.
func routed(event string, in []byte, repos []permissions.RepoDir, settings func(dir string) ([]byte, error), run taskhook.Runner) taskhook.Result {
	sent, _ := routerInput(in)
	var ans wire.RouterAnswer
	for _, r := range permissions.Route(event, sent, repos, settings) {
		ans.Repos = append(ans.Repos, wire.NewRouterRepo(r.Name, r.Dir, r.Hooks, r.Error, r.Decision, r.Rule))
	}
	data, err := json.Marshal(ans)
	if err != nil {
		panic(err)
	}
	var got wire.RouterAnswer
	if err := json.Unmarshal(data, &got); err != nil {
		panic(err)
	}
	return taskhook.Run(event, routerAnswer(got), in, run)
}

// fieldsOf is a struct's fields: name, type and tag.
func fieldsOf(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		out = append(out, f.Name+" "+f.Type.String()+" `"+string(f.Tag)+"`")
	}
	return out
}

// A task folder tasks/feat with backend and frontend worktrees, as the
// paths wispd gives; nothing on disk.
const taskDir = "/tasks/feat"

var featRepos = []permissions.RepoDir{
	{Name: "backend", Dir: "/tasks/feat/backend"},
	{Name: "frontend", Dir: "/tasks/feat/frontend"},
}

func names(rs []permissions.RepoDir) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Name)
	}
	return out
}

func call(tool string, input map[string]any, cwd string) map[string]any {
	return map[string]any{"tool_name": tool, "tool_input": input, "cwd": cwd, "hook_event_name": "PreToolUse"}
}

// taskhook keeps its own copy of the router's events and of the settings
// file's place, since it may import nothing: they are permissions'.
func TestTaskhookAgreesWithPermissions(t *testing.T) {
	if !reflect.DeepEqual(taskhook.ToolEvents, permissions.ToolEvents) {
		t.Errorf("taskhook.ToolEvents = %v, permissions.ToolEvents = %v", taskhook.ToolEvents, permissions.ToolEvents)
	}
	// A hook's shape: permissions reads a settings file by it, and refuses
	// one whose hooks don't fit; taskhook runs the hooks by it.
	if p, h := fieldsOf(reflect.TypeOf(permissions.HookSpec{})), fieldsOf(reflect.TypeOf(taskhook.HookSpec{})); !reflect.DeepEqual(p, h) {
		t.Errorf("permissions.HookSpec has %v, taskhook.HookSpec %v", p, h)
	}
	if taskhook.SettingsFile != permissions.SettingsFile {
		t.Errorf("taskhook.SettingsFile = %q, permissions.SettingsFile = %q", taskhook.SettingsFile, permissions.SettingsFile)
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

func TestRouterRouteRunsOnlyTheTargetReposHooks(t *testing.T) {
	f := blockingBackend()
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/frontend/a.ts"}, taskDir))
	res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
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

func TestRouterRouteBlocksWithTheReposMessage(t *testing.T) {
	f := blockingBackend()
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 {
		t.Fatalf("Exit = %d, want 2", res.Exit)
	}
	if string(res.Stderr) != "backend: no casting" {
		t.Errorf("Stderr = %q, want %q", res.Stderr, "backend: no casting")
	}
	want := []taskhook.Block{{Repo: "backend", Hook: "no-casting.sh", Target: "/tasks/feat/backend/a.go"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// A matcher is a whole tool name: Read isn't Edit.
	f = blockingBackend()
	in = input(t, call("Read", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	if res := routed("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 || len(f.runs) != 0 {
		t.Errorf("Read: Exit = %d, ran %v; want 0 and nothing run", res.Exit, f.runs)
	}
}

func TestRouterRouteRunsHooksInTheirRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PostToolUse": [
		{"matcher": "*", "hooks": [{"type": "command", "command": "fmt.sh"}]},
		{"hooks": [{"type": "command", "command": "lint.sh", "timeout": 5}]}
	]}}`}}
	in := input(t, call("Bash", map[string]any{"command": "go build"}, "/tasks/feat/backend"))
	routed("PostToolUse", in, featRepos, f.readSettings, f.run)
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

func TestRouterRouteDropsSessionLevelHooks(t *testing.T) {
	f := blockingBackend()
	in := input(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "hi", "cwd": "/tasks/feat/backend"})
	res := routed("UserPromptSubmit", in, featRepos, f.readSettings, f.run)
	if res.Exit != 0 || len(f.runs) != 0 || len(f.read) != 0 {
		t.Errorf("Exit = %d, ran %v, read %v; want 0 and nothing", res.Exit, f.runs, f.read)
	}
}

func TestRouterRouteWithNoRepoReadsNothing(t *testing.T) {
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
		if res := routed("PreToolUse", input(t, in), featRepos, never, noRun); res.Exit != 0 || len(res.Stdout) != 0 {
			t.Errorf("%v: Exit = %d, stdout %s; want 0 and nothing", in["tool_name"], res.Exit, res.Stdout)
		}
	}
	if res := routed("PreToolUse", []byte("not json"), featRepos, never, noRun); res.Exit != 0 {
		t.Errorf("bad input: Exit = %d, want 0", res.Exit)
	}
}

func TestRouterRouteMatchesAPathThroughASymlinkedTasksDir(t *testing.T) {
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
	repos := []permissions.RepoDir{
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
	if res := routed("PreToolUse", in, repos, f.readSettings, f.run); res.Exit != 2 {
		t.Errorf("Write through the real path: Exit = %d, want 2", res.Exit)
	}
	// And the other way round: recorded by the real path, called through the link.
	repos[0].Dir, repos[1].Dir = filepath.Join(real, "feat/backend"), filepath.Join(real, "feat/frontend")
	got := permissions.Targets(call("Bash", map[string]any{"command": "make"}, filepath.Join(link, "feat/backend/lib")), repos)
	if want := []string{"backend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Bash through the link: Targets = %v, want %v", names(got), want)
	}
	got = permissions.Targets(call("Bash", map[string]any{"command": "git -C frontend status"}, filepath.Join(link, "feat")), repos)
	if want := []string{"frontend"}; !reflect.DeepEqual(names(got), want) {
		t.Errorf("Bash from the task folder through the link: Targets = %v, want %v", names(got), want)
	}
}

func TestRouterRouteCombinesDecisionsAcrossRepos(t *testing.T) {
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
	res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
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
	if want := []taskhook.Block{{Repo: "frontend", Hook: "f-deny", Target: "make -C backend && cd frontend"}}; !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
}

func TestRouterRouteFirstBlockWinsAndStopsPreToolUse(t *testing.T) {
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
	res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 || string(res.Stderr) != "backend: backend says no" || len(f.runs) != 1 {
		t.Errorf("Exit = %d, Stderr = %q, ran %d; want 2, backend's message, one hook", res.Exit, res.Stderr, len(f.runs))
	}
}

func TestRouterRouteTreatsADecisionToBlockAsABlock(t *testing.T) {
	f := &fakeRepos{
		settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PostToolUse": [{"hooks": [{"type": "command", "command": "lint"}]}]}}`},
		results: map[string]struct {
			exit           int
			stdout, stderr string
		}{"lint": {stdout: `{"decision": "block", "reason": "lint failed"}`}},
	}
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	res := routed("PostToolUse", in, featRepos, f.readSettings, f.run)
	if res.Exit != 2 || !strings.Contains(string(res.Stderr), "backend: lint failed") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 and backend's reason", res.Exit, res.Stderr)
	}
}

func TestRouterRouteSkipsARepoWithNoSettings(t *testing.T) {
	f := &fakeRepos{}
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	if res := routed("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 || len(res.Stdout) != 0 {
		t.Errorf("Exit = %d, stdout %s; want 0 and nothing", res.Exit, res.Stdout)
	}
}

// decisionOf reads the permissionDecision and its reason from a result.
func decisionOf(t *testing.T, res taskhook.Result) (string, string) {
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

func TestRouterRouteAllowsByTheTargetReposRules(t *testing.T) {
	repos := []permissions.RepoDir{
		{Name: "backend", Dir: "/tasks/feat/backend"},
		{Name: "tools", Dir: "/tasks/feat/tools"},
	}
	f := &fakeRepos{settings: map[string]string{
		"/tasks/feat/backend": `{"permissions": {"allow": ["Bash(pnpm test:*)"], "deny": ["Bash(rm *)"]}}`,
		"/tasks/feat/tools":   `{"permissions": {"allow": ["Bash(sqlfluff lint:*)", "Bash(rm tmp/*)"]}}`,
	}}
	route := func(command, cwd string) taskhook.Result {
		t.Helper()
		return routed("PreToolUse", input(t, call("Bash", map[string]any{"command": command}, cwd)), repos, f.readSettings, f.run)
	}

	res := route("sqlfluff lint x", "/tasks/feat/tools")
	if d, reason := decisionOf(t, res); d != "allow" || !strings.HasPrefix(reason, "tools: ") {
		t.Errorf("in tools: decision %q (%q), want allow from tools", d, reason)
	}
	if res := route("sqlfluff lint x", "/tasks/feat/backend"); res.Exit != 0 || len(res.Stdout) != 0 {
		t.Errorf("in backend: Exit %d, stdout %s; want no decision", res.Exit, res.Stdout)
	}
	// From the task folder, every repo it names must allow it.
	if d, _ := decisionOf(t, route("cd tools && sqlfluff lint x", "/tasks/feat")); d != "allow" {
		t.Errorf("cd tools: decision %q, want allow", d)
	}
	if d, _ := decisionOf(t, route("sqlfluff lint tools/x backend/y", "/tasks/feat")); d != "" {
		t.Errorf("naming both: decision %q, want none", d)
	}
	// Any repo's deny denies it, and is a block.
	res = route("rm tmp/a tools/tmp/b backend/x", "/tasks/feat")
	if d, reason := decisionOf(t, res); d != "deny" || !strings.Contains(reason, "backend: ") || !strings.Contains(reason, "Bash(rm *)") {
		t.Errorf("rm: decision %q (%q), want backend's deny naming its rule", d, reason)
	}
	want := []taskhook.Block{{Repo: "backend", Hook: "permissions.deny: Bash(rm *)", Target: "rm tmp/a tools/tmp/b backend/x"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	// Rules are for PreToolUse only.
	in := input(t, call("Bash", map[string]any{"command": "sqlfluff lint x"}, "/tasks/feat/tools"))
	if res := routed("PostToolUse", in, repos, f.readSettings, f.run); len(res.Stdout) != 0 {
		t.Errorf("PostToolUse: stdout %s, want nothing", res.Stdout)
	}
}

func TestRouterRouteCombinesAHooksDecisionWithTheRules(t *testing.T) {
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
		if d, _ := decisionOf(t, routed("PreToolUse", in, featRepos, f.readSettings, f.run)); d != c.want {
			t.Errorf("%+v: decision %q, want %q", c, d, c.want)
		}
	}
}

func TestRouterUnreadableRepoSettingsBlockThatRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {`}}
	edit := func(path string) []byte {
		return input(t, call("Edit", map[string]any{"file_path": path}, taskDir))
	}
	res := routed("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, f.readSettings, f.run)
	if res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: can't read .claude/settings.json: ") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 naming backend's settings", res.Exit, res.Stderr)
	}
	want := []taskhook.Block{{Repo: "backend", Hook: ".claude/settings.json", Target: "/tasks/feat/backend/a.go"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	if res := routed("PreToolUse", edit("/tasks/feat/frontend/a.ts"), featRepos, f.readSettings, f.run); res.Exit != 0 {
		t.Errorf("frontend: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
	// A file it can't read at all blocks too.
	unreadable := func(dir string) ([]byte, error) { return nil, fs.ErrPermission }
	if res := routed("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, unreadable, f.run); res.Exit != 2 {
		t.Errorf("unreadable: Exit = %d, want 2", res.Exit)
	}
	// An empty file is no settings.
	f.settings["/tasks/feat/backend"] = " \n"
	if res := routed("PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos, f.readSettings, f.run); res.Exit != 0 {
		t.Errorf("empty: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
}

// A settings file whose parts are of the wrong type blocks with the text
// the in-process router gave, byte for byte: Go's type names in it are
// taskhook's, as they were. The text is Go's own, which differs between
// Go versions, so the old text is computed here: this Go's error for the
// old router's types, with their package, taskhook (oldSettingsError).
func TestRouterSettingsOfTheWrongTypeBlockWithTheOldText(t *testing.T) {
	const prefix = "backend: can't read .claude/settings.json: "
	for _, c := range []struct{ settings, oldType string }{
		{`{"hooks": {"PreToolUse": {}}}`, "taskhook.group"},
		{`{"hooks": {"PreToolUse": [{"hooks": {}}]}}`, "taskhook.hookSpec"},
		{`{"permissions": []}`, "taskhook.Permissions"},
	} {
		want := prefix + oldSettingsError(t, c.settings)
		if !strings.Contains(want, "of type ") || !strings.Contains(want, c.oldType) {
			t.Fatalf("%s: the old types' error is %q, want it to name %s", c.settings, want, c.oldType)
		}
		f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": c.settings}}
		in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
		res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
		if res.Exit != 2 || string(res.Stderr) != want {
			t.Errorf("%s: Exit = %d, Stderr = %q; want 2 and %q", c.settings, res.Exit, res.Stderr, want)
		}
		if strings.Contains(string(res.Stderr), "permissions.") {
			t.Errorf("%s: Stderr = %q names permissions' types", c.settings, res.Stderr)
		}
	}
}

// repoSettings, group, hookSpec and Permissions are the old in-process
// router's settings types, copied from taskhook at d99b9492 with their
// names: Go's error names the types, and on some versions the field path
// by type name too (repoSettings.hooks, group.hooks.hooks).
type (
	repoSettings struct {
		Hooks       map[string][]group `json:"hooks"`
		Permissions Permissions        `json:"permissions"`
	}
	group struct {
		Matcher string     `json:"matcher"`
		Hooks   []hookSpec `json:"hooks"`
	}
	hookSpec struct {
		Type      string   `json:"type"`
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		Timeout   float64  `json:"timeout"`
		OnFailure string   `json:"onFailure"`
	}
	Permissions struct{ Allow, Ask, Deny []string }
)

// oldSettingsError is the error the old router's types gave for settings,
// as this Go words it, with their package named taskhook, as it was.
func oldSettingsError(t *testing.T, settings string) string {
	t.Helper()
	var s repoSettings
	err := json.Unmarshal([]byte(settings), &s)
	if err == nil {
		t.Fatalf("%s decodes into the old types", settings)
	}
	return strings.ReplaceAll(err.Error(), "command.", "taskhook.")
}

func TestRouterRouteBlocksWhenAHookThatMustNotFailFails(t *testing.T) {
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
		res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
		if blocked := res.Exit == 2; blocked != c.blocks {
			t.Errorf("%+v: Exit = %d (%q), want blocked %v", c, res.Exit, res.Stderr, c.blocks)
			continue
		}
		if c.blocks {
			if !strings.HasPrefix(string(res.Stderr), "backend: ") || !strings.Contains(string(res.Stderr), `onFailure is "block"`) || !strings.Contains(string(res.Stderr), c.stderr) {
				t.Errorf("%+v: Stderr = %q, want backend's failure", c, res.Stderr)
			}
			if want := []taskhook.Block{{Repo: "backend", Hook: "guard", Target: "make"}}; !reflect.DeepEqual(res.Blocks, want) {
				t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
			}
		}
	}
}

// I5: a hook in exec form runs its command with its args, no shell.
func TestRouterRouteRunsAnExecFormHook(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PreToolUse": [{"matcher": "Bash",
		"hooks": [{"type": "command", "command": "${CLAUDE_PROJECT_DIR}/bin/guard", "args": ["${CLAUDE_PROJECT_DIR}/check.js", "--it's $HOME"]},
		          {"type": "command", "command": "plain.sh"},
		          {"type": "command", "command": "noargs", "args": []}]}]}}`}}
	in := input(t, call("Bash", map[string]any{"command": "make"}, "/tasks/feat/backend"))
	routed("PreToolUse", in, featRepos, f.readSettings, f.run)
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
func TestRouterRouteBlocksOnAHookItCantRun(t *testing.T) {
	for _, typ := range []string{"http", "mcp_tool", "prompt", "agent"} {
		f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PreToolUse": [{"matcher": "Edit",
			"hooks": [{"type": "` + typ + `", "url": "http://x", "prompt": "p"}]}]}}`}}
		in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
		res := routed("PreToolUse", in, featRepos, f.readSettings, f.run)
		if res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: wisp can't run its "+typ+" hook") {
			t.Errorf("%s: Exit = %d, Stderr = %q; want 2 naming backend's %s hook", typ, res.Exit, res.Stderr, typ)
		}
		if want := []taskhook.Block{{Repo: "backend", Hook: typ + " hook", Target: "/tasks/feat/backend/a.go"}}; !reflect.DeepEqual(res.Blocks, want) {
			t.Errorf("%s: Blocks = %+v, want %+v", typ, res.Blocks, want)
		}
		if len(res.Log) != 1 || !strings.Contains(res.Log[0], typ) {
			t.Errorf("%s: Log = %q, want a line naming the hook", typ, res.Log)
		}
		// A call its matcher doesn't take isn't blocked.
		in = input(t, call("Read", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
		if res := routed("PreToolUse", in, featRepos, f.readSettings, f.run); res.Exit != 0 {
			t.Errorf("%s: a Read: Exit = %d, want 0", typ, res.Exit)
		}
	}
}
