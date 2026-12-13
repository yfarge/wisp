package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTaskSettingsHasOnlyTheBaseAndTheRouter(t *testing.T) {
	base := []byte(`{
  "permissions": {"allow": ["Bash(ls:*)"]},
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "say done"}]}],
    "PreToolUse": [{"matcher": "mcp__linear__.*", "hooks": [{"type": "command", "command": "remind-linear"}]}]
  },
  "model": "opus"
}`)
	out, err := TaskSettings(base, "/opt/my bin/wisp")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if len(got) != 3 {
		t.Errorf("top-level keys = %d, want permissions, hooks and model:\n%s", len(got), out)
	}
	if string(got["model"]) != `"opus"` {
		t.Errorf("model = %s", got["model"])
	}
	if !strings.Contains(string(got["permissions"]), "Bash(ls:*)") {
		t.Errorf("permissions = %s", got["permissions"])
	}
	// Key order is kept: the file stays readable next to the base.
	if p, h, m := strings.Index(string(out), `"permissions"`), strings.Index(string(out), `"hooks"`), strings.Index(string(out), `"model"`); p >= h || h >= m {
		t.Errorf("keys out of order:\n%s", out)
	}

	var hooks map[string][]group
	if err := json.Unmarshal(got["hooks"], &hooks); err != nil {
		t.Fatal(err)
	}
	if len(hooks) != 3 {
		t.Errorf("hook events = %v, want Stop, PreToolUse and PostToolUse", hooks)
	}
	if len(hooks["Stop"]) != 1 || hooks["Stop"][0].Hooks[0].Command != "say done" {
		t.Errorf("Stop = %+v, want the base's hook", hooks["Stop"])
	}
	quoted := `'/opt/my bin/wisp'`
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		var routers []group
		for _, g := range hooks[event] {
			if strings.Contains(g.Hooks[0].Command, "_hook") {
				routers = append(routers, g)
			}
		}
		if len(routers) != 1 {
			t.Fatalf("%s router entries = %+v, want one", event, hooks[event])
		}
		r := routers[0]
		if r.Matcher != "*" || len(r.Hooks) != 1 || r.Hooks[0].Type != "command" || r.Hooks[0].Command != quoted+" _hook "+event || r.Hooks[0].Timeout != 1800 {
			t.Errorf("%s router = %+v", event, r)
		}
	}
	if len(hooks["PreToolUse"]) != 2 || hooks["PreToolUse"][0].Hooks[0].Command != "remind-linear" {
		t.Errorf("PreToolUse = %+v, want the base's hook, then the router", hooks["PreToolUse"])
	}
	if len(hooks["PostToolUse"]) != 1 {
		t.Errorf("PostToolUse = %+v, want only the router", hooks["PostToolUse"])
	}
}

func TestTaskSettingsWithNoBaseIsTheRouter(t *testing.T) {
	out, err := TaskSettings(nil, "/bin/wisp")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Hooks map[string][]group `json:"hooks"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if len(got.Hooks) != 2 || len(got.Hooks["PreToolUse"]) != 1 || len(got.Hooks["PostToolUse"]) != 1 {
		t.Errorf("hooks = %+v, want one router entry for each tool event", got.Hooks)
	}
}

func TestTaskSettingsRefusesABaseThatIsNotAnObject(t *testing.T) {
	if _, err := TaskSettings([]byte(`[1, 2]`), "/bin/wisp"); err == nil {
		t.Error("a base that isn't a JSON object was taken")
	}
}

// group is one of a settings file's hook groups, as the tests read them.
type group struct {
	Matcher string     `json:"matcher"`
	Hooks   []hookSpec `json:"hooks"`
}

// hookSpec is one hook of a group, as the tests read it.
type hookSpec struct {
	Type    string  `json:"type"`
	Command string  `json:"command"`
	Timeout float64 `json:"timeout"`
}
