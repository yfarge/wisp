package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/skill"
)

const existingSettings = `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "say done"}]},
      {"hooks": [{"type": "command", "command": "'/old/ws' hook claude Stop"}]}
    ]
  },
  "cleanupPeriodDays": 180
}`

func hookCommands(t *testing.T, settings []byte, event string) []string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &s); err != nil {
		t.Fatalf("settings don't parse: %v\n%s", err, settings)
	}
	var out []string
	for _, g := range s.Hooks[event] {
		for _, h := range g.Hooks {
			out = append(out, g.Matcher+"|"+h.Command)
		}
	}
	return out
}

func TestInstallHooksAddsOursAndKeepsTheRest(t *testing.T) {
	out, err := installHooks([]byte(existingSettings), "/bin/ws", false)
	if err != nil {
		t.Fatal(err)
	}
	stop := hookCommands(t, out, "Stop")
	if len(stop) != 2 || stop[0] != "|say done" || stop[1] != "|'/bin/ws' hook claude Stop" {
		t.Errorf("Stop hooks = %q", stop)
	}
	if pre := hookCommands(t, out, "PreToolUse"); len(pre) != 1 || pre[0] != "AskUserQuestion|'/bin/ws' hook claude PreToolUse" {
		t.Errorf("PreToolUse hooks = %q", pre)
	}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse", "PermissionRequest", "Notification", "StopFailure", "SessionStart", "SessionEnd", "CwdChanged"} {
		if len(hookCommands(t, out, ev)) != 1 {
			t.Errorf("%s hooks = %q", ev, hookCommands(t, out, ev))
		}
	}
	s := string(out)
	if !(strings.Index(s, `"model"`) < strings.Index(s, `"hooks"`) && strings.Index(s, `"hooks"`) < strings.Index(s, `"cleanupPeriodDays"`)) {
		t.Errorf("top-level key order changed:\n%s", s)
	}

	again, _ := installHooks(out, "/bin/ws", false)
	if string(again) != string(out) {
		t.Error("installing twice changed the settings")
	}
}

func TestInstallHooksRemoveTakesOnlyOurs(t *testing.T) {
	installed, _ := installHooks([]byte(existingSettings), "/bin/ws", false)
	out, err := installHooks(installed, "/bin/ws", true)
	if err != nil {
		t.Fatal(err)
	}
	if stop := hookCommands(t, out, "Stop"); len(stop) != 1 || stop[0] != "|say done" {
		t.Errorf("Stop hooks after remove = %q", stop)
	}
	if strings.Contains(string(out), "hook claude") || strings.Contains(string(out), "PreToolUse") {
		t.Errorf("our hooks or their empty events are left:\n%s", out)
	}
}

func TestInstallHooksIntoEmptySettings(t *testing.T) {
	for _, in := range []string{"", "{}"} {
		out, err := installHooks([]byte(in), "/bin/ws", false)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if len(hookCommands(t, out, "Stop")) != 1 {
			t.Errorf("%q: no Stop hook in\n%s", in, out)
		}
	}
}

func TestQueueLine(t *testing.T) {
	if got := queueLine(nil); got != "" {
		t.Errorf("empty queue = %q", got)
	}
}

func TestInstallHooksInstallsTheSkill(t *testing.T) {
	home := t.TempDir()
	if err := installSkill(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude", "skills", "wisp", "SKILL.md")
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, skill.Text) {
		t.Fatalf("skill not installed: %v", err)
	}
	// Ours is updated in place.
	if err := os.WriteFile(path, []byte("---\nname: wisp\nmanaged-by: wisp\n---\nold"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installSkill(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, skill.Text) {
		t.Error("a wisp-managed skill was not updated")
	}
	if err := removeSkill(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("--remove left the skill")
	}
}

func TestInstallHooksLeavesASkillThatIsntWisps(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "skills", "wisp", "SKILL.md")
	os.MkdirAll(filepath.Dir(path), 0o755)
	mine := []byte("---\nname: wisp\n---\nmy own notes\n")
	os.WriteFile(path, mine, 0o644)
	if err := installSkill(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, mine) {
		t.Error("overwrote a skill that isn't wisp's")
	}
	if err := removeSkill(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("--remove took a skill that isn't wisp's")
	}
}
