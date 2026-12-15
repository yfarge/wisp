package permissions

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
		"cat /tasks/feat/backend/go.mod":                           {"frontend", "backend"},
		"pushd .. && ls backend/lib":                               {"frontend", "backend"},
		"pnpm test":                                                {"frontend"},
		"echo ../backendish backend":                               {"frontend"},
		"ls ../backend2 /tasks/feat/backends/x":                    {"frontend"},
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
		"cd backend && ./scripts/db_shell.sh":      {"backend"},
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

// settingsOf reads settings from a map by dir, recording each dir read: a
// dir it doesn't hold has no settings file.
func settingsOf(m map[string]string, read *[]string) func(dir string) ([]byte, error) {
	return func(dir string) ([]byte, error) {
		*read = append(*read, dir)
		s, ok := m[dir]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(s), nil
	}
}

func callInput(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Each repo the call targets comes with its hooks for the event that take
// the tool, as its settings file writes them (compacted), in order: a hook of a type
// the router can't run is kept, for the router to block on, and a command
// hook without a command is left out.
func TestRouteGivesEachTargetRepoItsMatchingHooksAsWritten(t *testing.T) {
	var read []string
	settings := settingsOf(map[string]string{"/tasks/feat/backend": `{"hooks": {
		"PreToolUse": [
			{"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "a.sh", "timeout": 5, "extra": true}]},
			{"matcher": "Bash", "hooks": [{"type": "command", "command": "not-for-edits.sh"}]},
			{"hooks": [{"type": "command", "command": " "}, {"type": "http", "url": "http://x"}, {"command": "b.sh", "args": ["${CLAUDE_PROJECT_DIR}/x"]}]}
		],
		"PostToolUse": [{"hooks": [{"type": "command", "command": "post.sh"}]}]
	}}`}, &read)
	in := callInput(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	got := Route("PreToolUse", in, featRepos, settings)
	if len(got) != 1 || got[0].Name != "backend" || got[0].Dir != "/tasks/feat/backend" || got[0].Error != "" {
		t.Fatalf("Route = %+v, want backend alone", got)
	}
	var hooks []json.RawMessage
	if err := json.Unmarshal(got[0].Hooks, &hooks); err != nil {
		t.Fatalf("Hooks = %s: %v", got[0].Hooks, err)
	}
	want := []string{
		`{"type":"command","command":"a.sh","timeout":5,"extra":true}`,
		`{"type":"http","url":"http://x"}`,
		`{"command":"b.sh","args":["${CLAUDE_PROJECT_DIR}/x"]}`,
	}
	if len(hooks) != len(want) {
		t.Fatalf("Hooks = %s, want %d hooks", got[0].Hooks, len(want))
	}
	for i := range want {
		if string(hooks[i]) != want[i] {
			t.Errorf("hook %d = %s, want %s", i, hooks[i], want[i])
		}
	}
	if !reflect.DeepEqual(read, []string{"/tasks/feat/backend"}) {
		t.Errorf("read the settings of %v, want backend's alone", read)
	}
}

// A repo whose settings can't be read comes with why, the error as
// reading or parsing it gave it, and no hooks.
func TestRouteGivesTheErrorOfSettingsItCantRead(t *testing.T) {
	var read []string
	settings := settingsOf(map[string]string{"/tasks/feat/backend": `{"hooks": {`}, &read)
	in := callInput(t, call("Edit", map[string]any{"file_path": "/tasks/feat/backend/a.go"}, taskDir))
	wantErr := json.Unmarshal([]byte(`{"hooks": {`), &struct{}{})
	got := Route("PreToolUse", in, featRepos, settings)
	if len(got) != 1 || got[0].Error != wantErr.Error() || got[0].Hooks != nil {
		t.Errorf("Route = %+v, want backend with %q", got, wantErr)
	}
	unreadable := func(string) ([]byte, error) { return nil, fs.ErrPermission }
	if got := Route("PreToolUse", in, featRepos, unreadable); len(got) != 1 || got[0].Error != fs.ErrPermission.Error() {
		t.Errorf("unreadable: Route = %+v, want %q", got, fs.ErrPermission)
	}
	// A hook of the wrong shape fails the whole file, as Claude Code reads it.
	bad := settingsOf(map[string]string{"/tasks/feat/backend": `{"hooks": {"PreToolUse": [{"hooks": [{"command": "a", "timeout": "soon"}]}]}}`}, &read)
	if got := Route("PreToolUse", in, featRepos, bad); len(got) != 1 || !strings.Contains(got[0].Error, "timeout") {
		t.Errorf("a bad timeout: Route = %+v, want an error naming the timeout", got)
	}
	// An empty file, or none, is no settings.
	for _, s := range []func(string) ([]byte, error){
		settingsOf(map[string]string{"/tasks/feat/backend": " \n"}, &read),
		settingsOf(nil, &read),
		func(string) ([]byte, error) { return nil, errors.Join(fs.ErrNotExist) },
	} {
		if got := Route("PreToolUse", in, featRepos, s); len(got) != 1 || got[0].Error != "" || got[0].Hooks != nil || got[0].Decision != "" {
			t.Errorf("no settings: Route = %+v, want backend with nothing", got)
		}
	}
}

// On PreToolUse, each target repo comes with what its permission rules
// say, and the rule that said it; on PostToolUse, with none.
func TestRouteGivesTheRulesDecisionOnPreToolUse(t *testing.T) {
	var read []string
	settings := settingsOf(map[string]string{
		"/tasks/feat/backend":  `{"permissions": {"deny": ["Bash(rm *)"]}}`,
		"/tasks/feat/frontend": `{"permissions": {"allow": ["Bash(rm tmp/*)"]}}`,
	}, &read)
	in := callInput(t, call("Bash", map[string]any{"command": "rm tmp/a backend/x frontend/tmp/b"}, taskDir))
	got := Route("PreToolUse", in, featRepos, settings)
	want := []Repo{
		{RepoDir: featRepos[0], Decision: "deny", Rule: "permissions.deny: Bash(rm *)"},
		{RepoDir: featRepos[1], Decision: "allow", Rule: "permissions.allow: Bash(rm tmp/*)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PreToolUse: Route = %+v, want %+v", got, want)
	}
	got = Route("PostToolUse", in, featRepos, settings)
	if len(got) != 2 || got[0].Decision != "" || got[1].Rule != "" {
		t.Errorf("PostToolUse: Route = %+v, want no decisions", got)
	}
}

// A call no repo can be about reads no settings: another event, another
// tool, a call that targets none, or input that isn't JSON.
func TestRouteForNoRepoReadsNothing(t *testing.T) {
	never := func(dir string) ([]byte, error) {
		t.Errorf("read the settings of %s", dir)
		return nil, nil
	}
	for event, in := range map[string][]byte{
		"UserPromptSubmit": callInput(t, map[string]any{"prompt": "hi", "cwd": "/tasks/feat/backend"}),
		"PreToolUse":       callInput(t, call("mcp__linear__save_issue", map[string]any{"title": "x"}, "/tasks/feat/backend")),
		"PostToolUse":      callInput(t, call("Read", map[string]any{"file_path": "/tasks/feat/BRIEF.md"}, taskDir)),
		"Stop":             []byte("not json"),
	} {
		if got := Route(event, in, featRepos, never); len(got) != 0 {
			t.Errorf("%s: Route = %+v, want none", event, got)
		}
	}
	if got := Route("PreToolUse", []byte("not json"), featRepos, never); len(got) != 0 {
		t.Errorf("bad input: Route = %+v, want none", got)
	}
}

// A worktree recorded through a symlinked tasks folder is the target of
// a call that names it by its real path, and the other way round: the
// router runs backend's hook for a Write there (it was the router's
// test, which ran the hook and saw it block).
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
	repos := []RepoDir{
		{Name: "backend", Dir: filepath.Join(link, "feat/backend")},
		{Name: "frontend", Dir: filepath.Join(link, "feat/frontend")},
	}
	var read []string
	settings := settingsOf(map[string]string{repos[0].Dir: `{"hooks": {"PreToolUse": [{"matcher": "Write|Edit", "hooks": [{"type": "command", "command": "no-casting.sh", "timeout": 5}]}]}}`}, &read)
	in := callInput(t, call("Write", map[string]any{"file_path": filepath.Join(real, "feat/backend/lib/new/a.go")}, filepath.Join(real, "feat")))
	if got := Route("PreToolUse", in, repos, settings); len(got) != 1 || got[0].Name != "backend" || !strings.Contains(string(got[0].Hooks), "no-casting.sh") {
		t.Errorf("Write through the real path: Route = %+v, want backend with its hook", got)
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
