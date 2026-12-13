package command

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/taskhook"
)

func TestARepoHookRunsInItsRepoWithItsProjectDir(t *testing.T) {
	dir := t.TempDir()
	exit, out, errOut := runRepoHook(`echo "$CLAUDE_PROJECT_DIR"; pwd; cat; echo oops >&2; exit 2`, nil, dir, []byte("the input"), time.Minute)
	if exit != 2 {
		t.Errorf("exit = %d, want 2", exit)
	}
	real, _ := filepath.EvalSymlinks(dir)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] != dir || (lines[1] != dir && lines[1] != real) || lines[2] != "the input" {
		t.Errorf("stdout = %q, want the repo folder twice, then the input", out)
	}
	if strings.TrimSpace(string(errOut)) != "oops" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestARepoHookIsStoppedAtItsTimeout(t *testing.T) {
	start := time.Now()
	// The child keeps the output open: stopping sh alone would wait for it.
	exit, _, errOut := runRepoHook("sleep 30 & sleep 30", nil, t.TempDir(), nil, 200*time.Millisecond)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v, want it stopped at its timeout", took)
	}
	if exit == 0 || exit == 2 {
		t.Errorf("exit = %d, want a failure that neither passes nor blocks", exit)
	}
	if !strings.Contains(string(errOut), "timed out") {
		t.Errorf("stderr = %q, want it to say it timed out", errOut)
	}
}

func TestTheRouterLooksUpNoTaskForACallNoRepoCanBeAbout(t *testing.T) {
	lookup := func(cwd string) (*hookTask, error) {
		t.Errorf("looked up the task of %s", cwd)
		return nil, nil
	}
	for event, in := range map[string]string{
		"PreToolUse":       `{"tool_name": "mcp__linear__save_issue", "cwd": "/tasks/feat/backend", "tool_input": {}}`,
		"PostToolUse":      `{"tool_name": "WebFetch", "cwd": "/tasks/feat/backend", "tool_input": {}}`,
		"UserPromptSubmit": `{"prompt": "hi", "cwd": "/tasks/feat/backend"}`,
		"Stop":             `not json`,
	} {
		if res, _ := routeHook(event, []byte(in), lookup, taskhook.ReadSettings, runRepoHook); res.Exit != 0 {
			t.Errorf("%s: Exit = %d, want 0", event, res.Exit)
		}
	}
}

func TestTheRouterLetsACallThroughWhenItFindsNoTask(t *testing.T) {
	lookup := func(cwd string) (*hookTask, error) { return nil, task.ErrNotInTask }
	in := `{"tool_name": "Edit", "cwd": "/somewhere", "tool_input": {"file_path": "/somewhere/a"}}`
	res, err := routeHook("PreToolUse", []byte(in), lookup, taskhook.ReadSettings, runRepoHook)
	if res.Exit != 0 || len(res.Stderr) != 0 || err != nil {
		t.Errorf("Exit = %d, stderr %q, err %v; want 0, nothing and no router error", res.Exit, res.Stderr, err)
	}
	// A store it can't read is the router's own error; the call still goes through.
	lookup = func(cwd string) (*hookTask, error) { return nil, os.ErrPermission }
	if res, err := routeHook("PreToolUse", []byte(in), lookup, taskhook.ReadSettings, runRepoHook); res.Exit != 0 || err == nil {
		t.Errorf("Exit = %d, err %v; want 0 and a router error", res.Exit, err)
	}
}

func TestTaskSettingsReplaceALinkAndLeaveItsTarget(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "task.json")
	if err := os.WriteFile(base, []byte(`{"model": "opus"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, "ENG-1")
	if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "old.json")
	if err := os.WriteFile(old, []byte(`{"old": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, ".claude", "settings.json")
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}

	writeTaskSettings(&config.Config{Task: config.Task{Settings: base}}, folder, os.Stderr)

	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() {
		t.Errorf("settings.json is %v, want a regular file", fi.Mode())
	}
	got, _ := os.ReadFile(link)
	if !strings.Contains(string(got), `"opus"`) || !strings.Contains(string(got), "_hook PreToolUse") || strings.Contains(string(got), `"old"`) {
		t.Errorf("settings.json = %s, want the base and the router", got)
	}
	if b, _ := os.ReadFile(old); string(b) != `{"old": true}` {
		t.Errorf("the link's target changed: %s", b)
	}
}

// stateDir points wisp's state (its store and logs) at a temp folder, with
// a store as wispd leaves it, migrated: the hook router opens it without
// migrating, and waits for no wispd.
func stateDir(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("WISP_STATE_DIR", "")
	t.Setenv("TMUX_PANE", "") // no tmux lookups for the actor
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
}

func hookEvents(t *testing.T, kind string) []eventlog.Event {
	t.Helper()
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := eventlog.Find(st.DB, kind, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestARouterErrorLetsTheCallThroughAndIsLogged(t *testing.T) {
	stateDir(t)
	var out, errOut bytes.Buffer
	if exit := hookRouter([]string{"PreToolUse"}, strings.NewReader("not json"), &out, &errOut); exit != 0 || out.Len() != 0 {
		t.Errorf("bad input: exit %d, stdout %q; want 0 and nothing", exit, out.String())
	}
	// A crash in the router, once it knows the task.
	defer func(old func(string) (*hookTask, error)) { lookupHookTask = old }(lookupHookTask)
	lookupHookTask = func(cwd string) (*hookTask, error) {
		return &hookTask{Name: "ENG-1", ID: qid.Qid(fakeTask(1)), Repos: []taskhook.RepoDir{{Name: "backend", Dir: cwd}}}, nil
	}
	defer func(old func(string) ([]byte, error)) { hookSettings = old }(hookSettings)
	hookSettings = func(string) ([]byte, error) { panic("boom") }
	in := `{"tool_name": "Bash", "cwd": "/tasks/ENG-1/backend", "tool_input": {"command": "make"}}`
	if exit := hookRouter([]string{"PreToolUse"}, strings.NewReader(in), &out, &errOut); exit != 0 || out.Len() != 0 {
		t.Errorf("a crash: exit %d, stdout %q; want 0 and nothing", exit, out.String())
	}

	log, err := os.ReadFile(stateLog("hook.log"))
	if err != nil {
		t.Fatalf("no hook.log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], "PreToolUse") || !strings.Contains(string(log), "boom") {
		t.Errorf("hook.log = %q, want a line for the bad input and one for the crash", log)
	}
	got := hookEvents(t, eventlog.RouterError)
	if len(got) != 2 {
		t.Fatalf("router_error events = %+v, want 2", got)
	}
	if got[0].Task != "ENG-1" || got[0].Actor.Kind != actor.Agent || !strings.Contains(fmt.Sprint(got[0].Detail["error"]), "boom") {
		t.Errorf("the crash's event = %+v, want ENG-1's, by its agent, with the error", got[0])
	}
	if got[1].Task != "" || got[1].Detail["event"] != "PreToolUse" {
		t.Errorf("the bad input's event = %+v, want no task and the hook event", got[1])
	}
}

func TestBlocksAreRecorded(t *testing.T) {
	stateDir(t)
	backend := t.TempDir()
	if err := os.MkdirAll(filepath.Join(backend, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backend, ".claude", "settings.json"), []byte(`{
		"hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "echo no casting >&2; exit 2"}]}]},
		"permissions": {"deny": ["Bash(rm *)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(old func(string) (*hookTask, error)) { lookupHookTask = old }(lookupHookTask)
	lookupHookTask = func(cwd string) (*hookTask, error) {
		return &hookTask{Name: "ENG-1", ID: qid.Qid(fakeTask(1)), Repos: []taskhook.RepoDir{{Name: "backend", Dir: backend}}}, nil
	}
	run := func(call map[string]any) (int, string) {
		t.Helper()
		in, _ := json.Marshal(call)
		var out, errOut bytes.Buffer
		exit := hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), &out, &errOut)
		return exit, out.String() + errOut.String()
	}

	edit := filepath.Join(backend, "a.go")
	if exit, out := run(map[string]any{"tool_name": "Edit", "cwd": backend, "tool_input": map[string]any{"file_path": edit}}); exit != 2 {
		t.Errorf("the edit: exit %d (%s), want 2", exit, out)
	}
	if exit, out := run(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "rm -rf x"}}); exit != 0 || !strings.Contains(out, `"deny"`) {
		t.Errorf("the rm: exit %d (%s), want 0 and a deny", exit, out)
	}
	if exit, _ := run(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "make"}}); exit != 0 {
		t.Errorf("make: exit %d, want 0", exit)
	}

	got := hookEvents(t, eventlog.HookBlocked)
	if len(got) != 2 {
		t.Fatalf("hook_blocked events = %+v, want the edit's and the rm's", got)
	}
	want := []map[string]any{
		{"event": "PreToolUse", "tool": "Bash", "hook": "permissions.deny: Bash(rm *)", "repo": "backend", "target": "rm -rf x"},
		{"event": "PreToolUse", "tool": "Edit", "hook": "echo no casting >&2; exit 2", "repo": "backend", "target": edit},
	}
	for i, e := range got {
		if e.Task != "ENG-1" || string(e.TaskID) != fakeTask(1) || e.Repo != "backend" || e.Actor.Kind != actor.Agent {
			t.Errorf("event %d = %+v, want ENG-1's backend, by its agent", i, e)
		}
		if !reflect.DeepEqual(e.Detail, want[i]) {
			t.Errorf("event %d detail = %v, want %v", i, e.Detail, want[i])
		}
	}
}

// I5: exec form spawns the command with its args: no shell.
func TestARepoHookRunsInExecForm(t *testing.T) {
	dir := t.TempDir()
	exit, out, errOut := runRepoHook("printf", []string{"%s|", "a b", "$HOME", "it's"}, dir, nil, time.Minute)
	if exit != 0 || string(out) != "a b|$HOME|it's|" {
		t.Errorf("exit %d, stdout %q (%s); want each arg as written", exit, out, errOut)
	}
	// A command that isn't there fails without blocking.
	if exit, _, errOut := runRepoHook("no-such-hook-wisp", []string{}, dir, nil, time.Minute); exit == 0 || exit == 2 || len(errOut) == 0 {
		t.Errorf("missing command: exit %d, stderr %q; want a failure that says why", exit, errOut)
	}
}

// M1: the answer goes out before anything is recorded, so a failure in
// recording can't lose a block.
func TestTheAnswerIsWrittenBeforeTheBlockIsRecorded(t *testing.T) {
	stateDir(t)
	backend := t.TempDir()
	if err := os.MkdirAll(filepath.Join(backend, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backend, ".claude", "settings.json"), []byte(`{
		"hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "echo no >&2; exit 2"}]}]},
		"permissions": {"deny": ["Bash(rm *)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(old func(string) (*hookTask, error)) { lookupHookTask = old }(lookupHookTask)
	lookupHookTask = func(cwd string) (*hookTask, error) {
		return &hookTask{Name: "ENG-1", ID: qid.Qid(fakeTask(1)), Repos: []taskhook.RepoDir{{Name: "backend", Dir: backend}}}, nil
	}
	defer func(old func(...eventlog.Event)) { hookRecord = old }(hookRecord)
	hookRecord = func(...eventlog.Event) { panic("the store is gone") }

	in, _ := json.Marshal(map[string]any{"tool_name": "Edit", "cwd": backend, "tool_input": map[string]any{"file_path": filepath.Join(backend, "a")}})
	var out, errOut bytes.Buffer
	if exit := hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), &out, &errOut); exit != 2 || strings.TrimSpace(errOut.String()) != "backend: no" {
		t.Errorf("exit %d, stderr %q; want 2 and backend's message", exit, errOut.String())
	}
	in, _ = json.Marshal(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "rm x"}})
	out.Reset()
	if exit := hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), &out, &errOut); exit != 0 || !strings.Contains(out.String(), `"deny"`) {
		t.Errorf("exit %d, stdout %q; want the deny", exit, out.String())
	}
	if log, _ := os.ReadFile(stateLog("hook.log")); !strings.Contains(string(log), "the store is gone") {
		t.Errorf("hook.log = %q, want the recording's failure", log)
	}
}

// I5: a hook the router can't run blocks, and says so in hook.log.
func TestAHookTheRouterCantRunIsLoggedAndRecorded(t *testing.T) {
	stateDir(t)
	backend := t.TempDir()
	if err := os.MkdirAll(filepath.Join(backend, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backend, ".claude", "settings.json"), []byte(`{
		"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "http", "url": "http://localhost:1/check"}]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(old func(string) (*hookTask, error)) { lookupHookTask = old }(lookupHookTask)
	lookupHookTask = func(cwd string) (*hookTask, error) {
		return &hookTask{Name: "ENG-1", ID: qid.Qid(fakeTask(1)), Repos: []taskhook.RepoDir{{Name: "backend", Dir: backend}}}, nil
	}
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "make"}})
	var out, errOut bytes.Buffer
	if exit := hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), &out, &errOut); exit != 2 {
		t.Errorf("exit %d (%s), want 2", exit, errOut.String())
	}
	if log, _ := os.ReadFile(stateLog("hook.log")); !strings.Contains(string(log), "http hook") || !strings.Contains(string(log), "ENG-1") {
		t.Errorf("hook.log = %q, want a line naming the http hook and the task", log)
	}
	got := hookEvents(t, eventlog.HookBlocked)
	if len(got) != 1 || got[0].Detail["hook"] != "http hook" || got[0].Repo != "backend" {
		t.Errorf("hook_blocked events = %+v, want backend's http hook", got)
	}
}
