package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/config"
	"wisp/taskhook"
)

func TestARepoHookRunsInItsRepoWithItsProjectDir(t *testing.T) {
	dir := t.TempDir()
	exit, out, errOut := runRepoHook(`echo "$CLAUDE_PROJECT_DIR"; pwd; cat; echo oops >&2; exit 2`, dir, []byte("the input"), time.Minute)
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
	exit, _, errOut := runRepoHook("sleep 30 & sleep 30", t.TempDir(), nil, 200*time.Millisecond)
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
	lookup := func(cwd string) ([]taskhook.RepoDir, error) {
		t.Errorf("looked up the task of %s", cwd)
		return nil, nil
	}
	for event, in := range map[string]string{
		"PreToolUse":       `{"tool_name": "mcp__linear__save_issue", "cwd": "/tasks/feat/backend", "tool_input": {}}`,
		"PostToolUse":      `{"tool_name": "WebFetch", "cwd": "/tasks/feat/backend", "tool_input": {}}`,
		"UserPromptSubmit": `{"prompt": "hi", "cwd": "/tasks/feat/backend"}`,
		"Stop":             `not json`,
	} {
		if res := routeHook(event, []byte(in), lookup, taskhook.ReadSettings, runRepoHook); res.Exit != 0 {
			t.Errorf("%s: Exit = %d, want 0", event, res.Exit)
		}
	}
}

func TestTheRouterLetsACallThroughWhenItFindsNoTask(t *testing.T) {
	lookup := func(cwd string) ([]taskhook.RepoDir, error) { return nil, os.ErrNotExist }
	in := `{"tool_name": "Edit", "cwd": "/somewhere", "tool_input": {"file_path": "/somewhere/a"}}`
	if res := routeHook("PreToolUse", []byte(in), lookup, taskhook.ReadSettings, runRepoHook); res.Exit != 0 || len(res.Stderr) != 0 {
		t.Errorf("Exit = %d, stderr %q; want 0 and nothing", res.Exit, res.Stderr)
	}
}

func TestTaskSettingsReplaceALinkAndLeaveItsTarget(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "task.json")
	os.WriteFile(base, []byte(`{"model": "opus"}`), 0o644)
	folder := filepath.Join(home, "ENG-1")
	os.MkdirAll(filepath.Join(folder, ".claude"), 0o755)
	old := filepath.Join(home, "old.json")
	os.WriteFile(old, []byte(`{"old": true}`), 0o644)
	link := filepath.Join(folder, ".claude", "settings.json")
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}

	writeTaskSettings(&config.Config{Task: config.Task{Settings: base}}, folder)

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
