package command

import (
	"encoding/json"
	"strings"
	"testing"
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
