package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/apps/hooks/taskhook"
	"wisp/lib/wire"
)

// These are the router's routing tests: each call is decided as wispd
// decides it, crosses the wire as wispd's answer, and is run as _hook
// runs it (taskhook.Run). wispd's answers are recorded, one for each call
// these tests route, in routesFile: routed checks that a recording is of
// its call, with the same repos and settings, and runs its answer, and a
// run of every test fails on a recording no test routed (orphanRoutes).
// wispd's TestTheRoutersRecordedAnswersAreWispds checks that each recorded
// answer is what wispd's router route answers (answerFor), with the
// settings it read.
//
// A new or changed call is recorded in two steps: these tests, run with
// -record-routes, write the calls, and wispd's, run with -update-routes,
// decide them. A test can stop at an answer not decided yet, so run the
// two again until the file stops changing:
//
//	go test -run TestRouter -record-routes # in this package's folder
//	go test ./apps/wispd/internal/api -run TestTheRoutersRecordedAnswersAreWispds -update-routes

var recordRoutes = flag.Bool("record-routes", false, "write each call the routing tests route to routesFile, for wispd's -update-routes to decide")

// routesFile holds wispd's recorded answers to the routing tests' calls.
var routesFile = filepath.Join("testdata", "router-answers.json")

// recordedRoute is one call the routing tests route, and wispd's answer:
// the call as _hook sends it (none when it isn't JSON), the task's
// worktrees, what each worktree's settings file holds (a folder not
// named has none) or that none can be read, the settings files wispd
// read, in order, and its answer.
type recordedRoute struct {
	Name       string            `json:"name"`
	Event      string            `json:"event"`
	Call       json.RawMessage   `json:"call,omitempty"`
	Repos      []repoDir         `json:"repos"`
	Settings   map[string]string `json:"settings,omitempty"`
	Unreadable bool              `json:"unreadable,omitempty"`
	Read       []string          `json:"read"`
	Answer     wire.RouterAnswer `json:"answer"`
}

// repoDir is a worktree of the task: its repo's name and its folder.
type repoDir struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// routes are the recordings, read once, how many calls each test has
// routed so far, by its run (so -count runs a test again as it ran), and
// the recordings routed: a test's nth call is its recording named
// <test>#<n>.
var routes struct {
	once sync.Once
	mu   sync.Mutex
	all  []recordedRoute
	err  error
	seen map[*testing.T]int
	used map[string]bool
}

// routed routes one call as wispd and _hook do between them: wispd's
// answer is the one recorded for this call of the test, read with f's
// settings, and f runs its hooks. The settings wispd read are added to
// f.read.
func routed(t *testing.T, f *fakeRepos, event string, in []byte, repos []repoDir) taskhook.Result {
	t.Helper()
	routes.once.Do(func() {
		data, err := os.ReadFile(routesFile)
		if err == nil {
			err = json.Unmarshal(data, &routes.all)
		}
		if errors.Is(err, fs.ErrNotExist) && *recordRoutes {
			err = nil
		}
		routes.err, routes.seen, routes.used = err, map[*testing.T]int{}, map[string]bool{}
	})
	if routes.err != nil {
		t.Fatalf("reading %s: %v", routesFile, routes.err)
	}
	sent, _ := routerInput(in)
	routes.mu.Lock()
	routes.seen[t]++
	call := recordedRoute{Name: fmt.Sprintf("%s#%d", t.Name(), routes.seen[t]), Event: event, Call: sent, Repos: repos,
		Settings: maps.Clone(f.settings), Unreadable: f.unreadable}
	i := slices.IndexFunc(routes.all, func(r recordedRoute) bool { return r.Name == call.Name })
	if *recordRoutes {
		i = recordRoute(t, call, i)
	}
	var rec recordedRoute
	if i >= 0 {
		rec = routes.all[i]
		routes.used[rec.Name] = true
	}
	routes.mu.Unlock()
	switch {
	case i < 0 && !*recordRoutes:
		t.Fatalf("%s has no recorded answer in %s: record it (see hook_route_test.go)", call.Name, routesFile)
	case !sameCall(rec, call):
		t.Fatalf("%s's recording in %s is of another call: record it again (see hook_route_test.go)", call.Name, routesFile)
	}
	f.read = append(f.read, rec.Read...)
	return taskhook.Run(event, routerAnswer(rec.Answer), in, f.run)
}

// orphanRoutes names the recordings in routesFile that no routing test
// routed: a test renamed or removed, or one that routes fewer calls than
// it did. TestMain fails the run on one. Only a run of every test routes
// every recording, so a run that picks its tests (-run, -skip), or that
// routed nothing, finds none.
func orphanRoutes() []string {
	for _, name := range []string{"test.run", "test.skip"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return nil
		}
	}
	routes.mu.Lock()
	defer routes.mu.Unlock()
	if len(routes.used) == 0 {
		return nil
	}
	var orphans []string
	for _, r := range routes.all {
		if !routes.used[r.Name] {
			orphans = append(orphans, r.Name)
		}
	}
	return orphans
}

// sameCall reports whether a and b are recordings of one call, with the
// same repos and settings.
func sameCall(a, b recordedRoute) bool {
	return a.Event == b.Event && compact(a.Call) == compact(b.Call) && slices.Equal(a.Repos, b.Repos) &&
		maps.Equal(a.Settings, b.Settings) && a.Unreadable == b.Unreadable
}

// compact is JSON without its spaces; "" for none.
func compact(j json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, j) != nil {
		return string(j)
	}
	return b.String()
}

// recordRoute writes call into routesFile at i (at the end when i < 0),
// keeping wispd's answer and reads when the call is the one recorded
// there, and gives where it is. Its caller holds routes.mu.
func recordRoute(t *testing.T, call recordedRoute, i int) int {
	t.Helper()
	switch {
	case i < 0:
		routes.all, i = append(routes.all, call), len(routes.all)
	case !sameCall(routes.all[i], call):
		routes.all[i] = call
	}
	data, err := json.MarshalIndent(routes.all, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(routesFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(routesFile, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return i
}

// A task folder tasks/feat with backend and frontend worktrees, as the
// paths wispd gives; nothing on disk.
const taskDir = "/tasks/feat"

var featRepos = []repoDir{
	{Name: "backend", Dir: "/tasks/feat/backend"},
	{Name: "frontend", Dir: "/tasks/feat/frontend"},
}

func call(tool string, input map[string]any, cwd string) map[string]any {
	return map[string]any{"tool_name": tool, "tool_input": input, "cwd": cwd, "hook_event_name": "PreToolUse"}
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

// fakeRepos is the task's worktrees: each one's settings file, by dir (a
// dir not here has none), or none readable when unreadable is set. It
// records the settings wispd read (read), and each hook run; a hook's
// result comes from results by command (exit 0 by default).
type fakeRepos struct {
	settings   map[string]string
	unreadable bool
	results    map[string]struct {
		exit           int
		stdout, stderr string
	}
	read []string
	runs []ran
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
	res := routed(t, f, "PreToolUse", in, featRepos)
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
	res := routed(t, f, "PreToolUse", in, featRepos)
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
	if res := routed(t, f, "PreToolUse", in, featRepos); res.Exit != 0 || len(f.runs) != 0 {
		t.Errorf("Read: Exit = %d, ran %v; want 0 and nothing run", res.Exit, f.runs)
	}
}

func TestRouterRouteRunsHooksInTheirRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {"PostToolUse": [
		{"matcher": "*", "hooks": [{"type": "command", "command": "fmt.sh"}]},
		{"hooks": [{"type": "command", "command": "lint.sh", "timeout": 5}]}
	]}}`}}
	in := input(t, call("Bash", map[string]any{"command": "go build"}, "/tasks/feat/backend"))
	routed(t, f, "PostToolUse", in, featRepos)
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
	res := routed(t, f, "UserPromptSubmit", in, featRepos)
	if res.Exit != 0 || len(f.runs) != 0 || len(f.read) != 0 {
		t.Errorf("Exit = %d, ran %v, read %v; want 0 and nothing", res.Exit, f.runs, f.read)
	}
}

func TestRouterRouteWithNoRepoReadsNothing(t *testing.T) {
	f := &fakeRepos{}
	for _, in := range []map[string]any{
		call("Bash", map[string]any{"command": "ls"}, taskDir),
		call("mcp__linear__save_issue", map[string]any{"title": "x"}, "/tasks/feat/backend"),
		call("Read", map[string]any{"file_path": "/tasks/feat/BRIEF.md"}, taskDir),
	} {
		if res := routed(t, f, "PreToolUse", input(t, in), featRepos); res.Exit != 0 || len(res.Stdout) != 0 {
			t.Errorf("%v: Exit = %d, stdout %s; want 0 and nothing", in["tool_name"], res.Exit, res.Stdout)
		}
	}
	if res := routed(t, f, "PreToolUse", []byte("not json"), featRepos); res.Exit != 0 {
		t.Errorf("bad input: Exit = %d, want 0", res.Exit)
	}
	if len(f.read) != 0 || len(f.runs) != 0 {
		t.Errorf("read the settings of %v and ran %+v, want nothing", f.read, f.runs)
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
	res := routed(t, f, "PreToolUse", in, featRepos)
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
	res := routed(t, f, "PreToolUse", in, featRepos)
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
	res := routed(t, f, "PostToolUse", in, featRepos)
	if res.Exit != 2 || !strings.Contains(string(res.Stderr), "backend: lint failed") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 and backend's reason", res.Exit, res.Stderr)
	}
}

func TestRouterRouteSkipsARepoWithNoSettings(t *testing.T) {
	f := &fakeRepos{}
	in := input(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	if res := routed(t, f, "PreToolUse", in, featRepos); res.Exit != 0 || len(res.Stdout) != 0 {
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
	repos := []repoDir{
		{Name: "backend", Dir: "/tasks/feat/backend"},
		{Name: "tools", Dir: "/tasks/feat/tools"},
	}
	f := &fakeRepos{settings: map[string]string{
		"/tasks/feat/backend": `{"permissions": {"allow": ["Bash(pnpm test:*)"], "deny": ["Bash(rm *)"]}}`,
		"/tasks/feat/tools":   `{"permissions": {"allow": ["Bash(sqlfluff lint:*)", "Bash(rm tmp/*)"]}}`,
	}}
	route := func(command, cwd string) taskhook.Result {
		t.Helper()
		return routed(t, f, "PreToolUse", input(t, call("Bash", map[string]any{"command": command}, cwd)), repos)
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
	if res := routed(t, f, "PostToolUse", in, repos); len(res.Stdout) != 0 {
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
		if d, _ := decisionOf(t, routed(t, f, "PreToolUse", in, featRepos)); d != c.want {
			t.Errorf("%+v: decision %q, want %q", c, d, c.want)
		}
	}
}

func TestRouterUnreadableRepoSettingsBlockThatRepo(t *testing.T) {
	f := &fakeRepos{settings: map[string]string{"/tasks/feat/backend": `{"hooks": {`}}
	edit := func(path string) []byte {
		return input(t, call("Edit", map[string]any{"file_path": path}, taskDir))
	}
	res := routed(t, f, "PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos)
	if res.Exit != 2 || !strings.HasPrefix(string(res.Stderr), "backend: can't read .claude/settings.json: ") {
		t.Errorf("Exit = %d, Stderr = %q; want 2 naming backend's settings", res.Exit, res.Stderr)
	}
	want := []taskhook.Block{{Repo: "backend", Hook: ".claude/settings.json", Target: "/tasks/feat/backend/a.go"}}
	if !reflect.DeepEqual(res.Blocks, want) {
		t.Errorf("Blocks = %+v, want %+v", res.Blocks, want)
	}
	if res := routed(t, f, "PreToolUse", edit("/tasks/feat/frontend/a.ts"), featRepos); res.Exit != 0 {
		t.Errorf("frontend: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
	// A file it can't read at all blocks too.
	unreadable := &fakeRepos{unreadable: true}
	if res := routed(t, unreadable, "PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos); res.Exit != 2 {
		t.Errorf("unreadable: Exit = %d, want 2", res.Exit)
	}
	// An empty file is no settings.
	f.settings["/tasks/feat/backend"] = " \n"
	if res := routed(t, f, "PreToolUse", edit("/tasks/feat/backend/a.go"), featRepos); res.Exit != 0 {
		t.Errorf("empty: Exit = %d (%s), want 0", res.Exit, res.Stderr)
	}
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
		res := routed(t, f, "PreToolUse", in, featRepos)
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
	routed(t, f, "PreToolUse", in, featRepos)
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
		res := routed(t, f, "PreToolUse", in, featRepos)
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
		if res := routed(t, f, "PreToolUse", in, featRepos); res.Exit != 0 {
			t.Errorf("%s: a Read: Exit = %d, want 0", typ, res.Exit)
		}
	}
}
