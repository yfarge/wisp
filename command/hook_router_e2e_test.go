package command

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

const routerConfig = "[task]\nsettings = \"~/task-settings.json\"\n\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n"

// taskSettings reads a task folder's settings.json, failing unless it's a
// regular file with the router in.
func (s *sandbox) taskSettings(taskName string) string {
	s.t.Helper()
	p := s.path("worktrees/" + taskName + "/.claude/settings.json")
	fi, err := os.Lstat(p)
	if err != nil {
		s.t.Fatalf("no task settings: %v", err)
	}
	if !fi.Mode().IsRegular() {
		s.t.Fatalf("%s is %v, want a regular file", p, fi.Mode())
	}
	b, _ := os.ReadFile(p)
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		if !strings.Contains(string(b), s.bin+"' _hook "+event) {
			s.t.Errorf("%s has no router for %s:\n%s", p, event, b)
		}
	}
	return string(b)
}

func TestATasksSettingsAreWrittenOnAddAndResume(t *testing.T) {
	s := newSandbox(t, routerConfig)
	s.write("task-settings.json", `{"model": "opus"}`)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "ENG-1", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if got := s.taskSettings("ENG-1"); !strings.Contains(got, `"opus"`) {
		t.Errorf("settings.json doesn't have the [task] settings:\n%s", got)
	}

	// A change to the task-wide file reaches the task on resume, and a
	// settings.json linked there by an older wisp is replaced.
	s.write("task-settings.json", `{"model": "sonnet"}`)
	link := s.path("worktrees/ENG-1/.claude/settings.json")
	os.Remove(link)
	if err := os.Symlink(s.path("task-settings.json"), link); err != nil {
		t.Fatal(err)
	}
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "resume", "ENG-1", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if got := s.taskSettings("ENG-1"); !strings.Contains(got, `"sonnet"`) {
		t.Errorf("settings.json doesn't have the changed [task] settings:\n%s", got)
	}
	if b, _ := os.ReadFile(s.path("task-settings.json")); string(b) != `{"model": "sonnet"}` {
		t.Errorf("the [task] settings file changed: %s", b)
	}
}

// hook runs wisp _hook as Claude Code would: the call on stdin.
func (s *sandbox) hook(event string, call map[string]any) (exit int, stdout, stderr string) {
	s.t.Helper()
	in, _ := json.Marshal(call)
	cmd := exec.Command(s.bin, "_hook", event)
	cmd.Dir = s.path("worktrees/ENG-1")
	cmd.Env = s.env
	cmd.Stdin = bytes.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		exit = ee.ExitCode()
	} else if err != nil {
		s.t.Fatal(err)
	}
	return exit, out.String(), errOut.String()
}

func TestTheRouterRunsARepoHookOnlyForWorkInThatRepo(t *testing.T) {
	s := taskSandbox(t, "")
	backend := s.path("worktrees/ENG-1/backend")
	s.write("worktrees/ENG-1/backend/.claude/settings.json", `{"hooks": {"PreToolUse": [{"matcher": "Edit|Write",
		"hooks": [{"type": "command", "command": "echo \"$CLAUDE_PROJECT_DIR\" > \"$CLAUDE_PROJECT_DIR/ran\"; echo no casting >&2; exit 2"}]}]}}`)
	edit := func(path string) map[string]any {
		return map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit", "cwd": s.path("worktrees/ENG-1"),
			"tool_input": map[string]any{"file_path": path, "old_string": "a", "new_string": "b"}}
	}

	if exit, _, stderr := s.hook("PreToolUse", edit(s.path("worktrees/ENG-1/frontend/a.ts"))); exit != 0 {
		t.Errorf("an edit in frontend: exit %d (%s), want 0", exit, stderr)
	}
	if exists(filepath.Join(backend, "ran")) {
		t.Error("backend's hook ran for an edit in frontend")
	}

	exit, _, stderr := s.hook("PreToolUse", edit(filepath.Join(backend, "a.go")))
	if exit != 2 || strings.TrimSpace(stderr) != "backend: no casting" {
		t.Errorf("an edit in backend: exit %d, stderr %q; want 2 and backend's message", exit, stderr)
	}
	if b, _ := os.ReadFile(filepath.Join(backend, "ran")); strings.TrimSpace(string(b)) != backend {
		t.Errorf("CLAUDE_PROJECT_DIR = %q, want %s", b, backend)
	}
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := eventlog.Find(st.DB, eventlog.HookBlocked, "ENG-1", "backend", "")
	st.Close()
	if err != nil || len(blocked) != 1 || blocked[0].Detail["tool"] != "Edit" || blocked[0].Actor.Kind != actor.Agent {
		t.Errorf("hook_blocked events = %+v (%v), want backend's block of the edit, by the agent", blocked, err)
	}

	// Outside any task, the router lets everything through.
	outside := edit(filepath.Join(backend, "a.go"))
	outside["cwd"] = s.home
	outside["tool_input"] = map[string]any{"file_path": s.path("src/backend/a.go")}
	if exit, _, stderr := s.hook("PreToolUse", outside); exit != 0 {
		t.Errorf("outside a task: exit %d (%s), want 0", exit, stderr)
	}
}
