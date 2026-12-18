package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

const routerConfig = "[task]\nsettings = \"~/task-settings.json\"\n\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"

// taskSettings reads a task folder's settings.json, failing unless it's a
// regular file with the router in.
func (s *sandbox) taskSettings(taskName string) string {
	s.T.Helper()
	p := s.Path("worktrees/" + taskName + "/.claude/settings.json")
	fi, err := os.Lstat(p)
	if err != nil {
		s.T.Fatalf("no task settings: %v", err)
	}
	if !fi.Mode().IsRegular() {
		s.T.Fatalf("%s is %v, want a regular file", p, fi.Mode())
	}
	b, _ := os.ReadFile(p)
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		if !strings.Contains(string(b), s.Bin+"' _hook "+event) {
			s.T.Errorf("%s has no router for %s:\n%s", p, event, b)
		}
	}
	return string(b)
}

func TestATasksSettingsAreWrittenOnAddAndResume(t *testing.T) {
	s := newSandbox(t, routerConfig)
	s.Write("task-settings.json", `{"model": "opus"}`)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "cache-tab", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if got := s.taskSettings("cache-tab"); !strings.Contains(got, `"opus"`) {
		t.Errorf("settings.json doesn't have the [task] settings:\n%s", got)
	}

	// A change to the task-wide file reaches the task on resume, and a
	// settings.json linked there by an older wisp is replaced.
	s.Write("task-settings.json", `{"model": "sonnet"}`)
	link := s.Path("worktrees/cache-tab/.claude/settings.json")
	os.Remove(link)
	if err := os.Symlink(s.Path("task-settings.json"), link); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "resume", "cache-tab", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if got := s.taskSettings("cache-tab"); !strings.Contains(got, `"sonnet"`) {
		t.Errorf("settings.json doesn't have the changed [task] settings:\n%s", got)
	}
	if b, _ := os.ReadFile(s.Path("task-settings.json")); string(b) != `{"model": "sonnet"}` {
		t.Errorf("the [task] settings file changed: %s", b)
	}
}

// hook runs wisp _hook as Claude Code would: the call on stdin.
func (s *sandbox) hook(event string, call map[string]any) (exit int, stdout, stderr string) {
	s.T.Helper()
	in, _ := json.Marshal(call)
	cmd := exec.Command(s.Bin, "_hook", event)
	cmd.Dir = s.Path("worktrees/cache-tab")
	cmd.Env = s.Env
	cmd.Stdin = bytes.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		exit = ee.ExitCode()
	} else if err != nil {
		s.T.Fatal(err)
	}
	return exit, out.String(), errOut.String()
}

func TestTheRouterRunsARepoHookOnlyForWorkInThatRepo(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.Path("worktrees/cache-tab/backend")
	s.Write("worktrees/cache-tab/backend/.claude/settings.json", `{"hooks": {"PreToolUse": [{"matcher": "Edit|Write",
		"hooks": [{"type": "command", "command": "echo \"$CLAUDE_PROJECT_DIR\" > \"$CLAUDE_PROJECT_DIR/ran\"; echo no casting >&2; exit 2"}]}]}}`)
	edit := func(path string) map[string]any {
		return map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit", "cwd": s.Path("worktrees/cache-tab"),
			"tool_input": map[string]any{"file_path": path, "old_string": "a", "new_string": "b"}}
	}

	if exit, _, stderr := s.hook("PreToolUse", edit(s.Path("worktrees/cache-tab/frontend/a.ts"))); exit != 0 {
		t.Errorf("an edit in frontend: exit %d (%s), want 0", exit, stderr)
	}
	if testkit.Exists(filepath.Join(backend, "ran")) {
		t.Error("backend's hook ran for an edit in frontend")
	}

	exit, _, stderr := s.hook("PreToolUse", edit(filepath.Join(backend, "a.go")))
	if exit != 2 || strings.TrimSpace(stderr) != "backend: no casting" {
		t.Errorf("an edit in backend: exit %d, stderr %q; want 2 and backend's message", exit, stderr)
	}
	if b, _ := os.ReadFile(filepath.Join(backend, "ran")); strings.TrimSpace(string(b)) != backend {
		t.Errorf("CLAUDE_PROJECT_DIR = %q, want %s", b, backend)
	}
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := eventlog.Find(st.DB, eventlog.HookBlocked, "cache-tab", "backend", "")
	st.Close()
	if err != nil || len(blocked) != 1 || blocked[0].Detail["tool"] != "Edit" || blocked[0].Actor.Kind != actor.Agent {
		t.Errorf("hook_blocked events = %+v (%v), want backend's block of the edit, by the agent", blocked, err)
	}

	// Outside any task, the router lets everything through.
	outside := edit(filepath.Join(backend, "a.go"))
	outside["cwd"] = s.Home
	outside["tool_input"] = map[string]any{"file_path": s.Path("src/backend/a.go")}
	if exit, _, stderr := s.hook("PreToolUse", outside); exit != 0 {
		t.Errorf("outside a task: exit %d (%s), want 0", exit, stderr)
	}
}

// routerCall is a tool call's hook input, as Claude Code gives it.
func routerCall(event, tool, cwd string, input map[string]any) string {
	b, _ := json.Marshal(map[string]any{"session_id": "S", "transcript_path": "/t.jsonl", "hook_event_name": event,
		"tool_name": tool, "tool_use_id": "U", "cwd": cwd, "tool_input": input})
	return string(b)
}

// stopForGood stops the sandbox's wispd and keeps it from starting again.
func (s *sandbox) stopForGood() {
	s.T.Helper()
	s.StopWispd()
	s.NoDaemon = true
}

// _hook asks wispd which of the call's repos' hooks to run, and runs them
// itself, in their repo: it never opens the store.
func TestTheRouterRunsTheReposHooksFromWispdsAnswer(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.Path("worktrees/cache-tab/backend")
	s.Write("worktrees/cache-tab/backend/.claude/settings.json", `{"hooks": {"PreToolUse": [{"matcher": "Edit|Write",
		"hooks": [{"type": "command", "command": "echo \"$CLAUDE_PROJECT_DIR\" > \"$CLAUDE_PROJECT_DIR/ran\"; echo no casting >&2; exit 2"}]}]}}`)
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	in := routerCall("PreToolUse", "Edit", s.Path("worktrees/cache-tab"), map[string]any{"file_path": filepath.Join(backend, "a.go")})
	stdout, stderr, code := s.WispSplit("_hook", s.Path("worktrees/cache-tab"), nil, in, "_hook", "PreToolUse")
	if code != 2 || stdout != "" || strings.TrimSpace(stderr) != "backend: no casting" {
		t.Errorf("_hook PreToolUse = %d, stdout %q, stderr %q; want 2 and backend's message", code, stdout, stderr)
	}
	if b, _ := os.ReadFile(filepath.Join(backend, "ran")); strings.TrimSpace(string(b)) != backend {
		t.Errorf("CLAUDE_PROJECT_DIR = %q, want %s", b, backend)
	}
	if got := s.spooled(); len(got) != 0 {
		t.Errorf("spool/new holds %d envelopes, want none: wispd took the block", len(got))
	}
}

// With wispd down, PreToolUse asks you, and runs no repo hook: it has no
// answer to run them from. It exits 0 with only the "ask" JSON, at the
// router's real budget (F16: no clock).
func TestTheRouterAsksWhenWispdIsDown(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.Path("worktrees/cache-tab/backend")
	s.Write("worktrees/cache-tab/backend/.claude/settings.json", `{"hooks": {"PreToolUse": [{"matcher": "Edit",
		"hooks": [{"type": "command", "command": "touch \"$CLAUDE_PROJECT_DIR/ran\""}]}]}}`)
	s.stopForGood()
	in := routerCall("PreToolUse", "Edit", backend, map[string]any{"file_path": filepath.Join(backend, "a.go")})
	stdout, stderr, code := s.WispSplit("_hook", backend, realBudget, in, "_hook", "PreToolUse")
	if code != 0 || stdout != askJSON || stderr != "" {
		t.Errorf("_hook PreToolUse = %d, stdout %q, stderr %q; want 0 and %s", code, stdout, stderr, askJSON)
	}
	if testkit.Exists(filepath.Join(backend, "ran")) {
		t.Error("backend's hook ran without wispd's answer")
	}
	if got := s.spooled(); len(got) != 0 {
		t.Errorf("spool/new holds %d envelopes, want none", len(got))
	}
}

// With wispd down, PostToolUse spools the call, with only what wispd
// reads of it, and its repo hook doesn't run. wispd applies the envelope
// when it starts.
func TestPostToolUseSpoolsWhenWispdIsDown(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.Path("worktrees/cache-tab/backend")
	s.Write("worktrees/cache-tab/backend/.claude/settings.json", `{"hooks": {"PostToolUse": [{"matcher": "Bash",
		"hooks": [{"type": "command", "command": "touch \"$CLAUDE_PROJECT_DIR/ran\""}]}]}}`)
	s.stopForGood()
	in := routerCall("PostToolUse", "Bash", backend, map[string]any{"command": "echo a-secret"})
	stdout, stderr, code := s.WispSplit("_hook", backend, realBudget, in, "_hook", "PostToolUse")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("_hook PostToolUse = %d, stdout %q, stderr %q; want 0 and nothing", code, stdout, stderr)
	}
	if testkit.Exists(filepath.Join(backend, "ran")) {
		t.Error("backend's PostToolUse hook ran without wispd's answer")
	}
	got := s.spooled()
	if len(got) != 1 {
		t.Fatalf("spool/new holds %d envelopes, want 1", len(got))
	}
	if strings.Contains(got[0], "a-secret") {
		t.Errorf("the spooled envelope holds the call's input:\n%s", got[0])
	}
	e := envelopeOf(t, got[0])
	var p map[string]any
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if e.Harness != "router" || e.Event != "PostToolUse" || p["tool_name"] != "Bash" || p["tool_use_id"] != "U" || p["session_id"] != "S" || p["cwd"] != backend {
		t.Errorf("the spooled envelope is %+v with %v, want router's PostToolUse of the call", e, p)
	}

	s.NoDaemon = false
	s.StartWispd() // drains the spool before it serves
	if got := s.spooled(); len(got) != 0 {
		t.Errorf("after wispd started, spool/new holds %d envelopes, want none", len(got))
	}
	// Applied, not set aside: its id is in the inbox, and nothing is bad.
	if bad, err := os.ReadDir(s.Path("state/wisp/spool/bad")); err != nil && !os.IsNotExist(err) || len(bad) != 0 {
		t.Errorf("spool/bad holds %v (%v), want nothing", bad, err)
	}
	if got := s.query("SELECT harness FROM hook_inbox WHERE id = '" + e.ID + "'"); got != "router" {
		t.Errorf("hook_inbox has %q for the spooled PostToolUse, want it applied as router's", got)
	}
}

// A block reaches wispd, which records it as hook_blocked, by the agent:
// _hook never opens the store.
func TestABlockIsRecordedThroughWispd(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.Path("worktrees/cache-tab/backend")
	s.Write("worktrees/cache-tab/backend/.claude/settings.json", `{"permissions": {"deny": ["Bash(rm *)"]}}`)
	s.CLIEnv = []string{"WISP_FORBID_STORE=1"}
	in := routerCall("PreToolUse", "Bash", backend, map[string]any{"command": "rm -rf x"})
	stdout, stderr, code := s.WispSplit("_hook", backend, nil, in, "_hook", "PreToolUse")
	if code != 0 || !strings.Contains(stdout, `"permissionDecision":"deny"`) || stderr != "" {
		t.Errorf("_hook PreToolUse = %d, stdout %q, stderr %q; want 0 and a deny", code, stdout, stderr)
	}
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := eventlog.Find(st.DB, eventlog.HookBlocked, "cache-tab", "backend", "")
	st.Close()
	if err != nil || len(blocked) != 1 {
		t.Fatalf("hook_blocked events = %+v (%v), want backend's block of the rm", blocked, err)
	}
	want := map[string]any{"event": "PreToolUse", "tool": "Bash", "hook": "permissions.deny: Bash(rm *)", "repo": "backend", "target": "rm -rf x"}
	if e := blocked[0]; !reflect.DeepEqual(e.Detail, want) || e.Actor.Kind != actor.Agent || e.TaskID == "" {
		t.Errorf("the event = %+v, want %v in cache-tab, by the agent", e, want)
	}
}

// askJSON is what PreToolUse answers when wispd doesn't answer (Decision 22).
const askJSON = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"wisp couldn't reach wispd; asking you"}}`
