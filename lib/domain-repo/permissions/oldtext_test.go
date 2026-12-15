package permissions_test

import (
	"encoding/json"
	"strings"
	"testing"

	"wisp/lib/domain-repo/permissions"
)

// A settings file whose parts are of the wrong type gives the error the
// in-process router gave, byte for byte, which the router blocks with:
// Go's type names in it are taskhook's, as they were. The text is Go's
// own, which differs between Go versions, so the old text is computed
// here: this Go's error for the old router's types, with their package,
// taskhook (oldSettingsError).
func TestRouterSettingsOfTheWrongTypeBlockWithTheOldText(t *testing.T) {
	for _, c := range []struct{ settings, oldType string }{
		{`{"hooks": {"PreToolUse": {}}}`, "taskhook.group"},
		{`{"hooks": {"PreToolUse": [{"hooks": {}}]}}`, "taskhook.hookSpec"},
		{`{"hooks": {"PreToolUse": [{"hooks": [5]}]}}`, "taskhook.hookSpec"},
		{`{"permissions": []}`, "taskhook.Permissions"},
	} {
		want := oldSettingsError(t, c.settings)
		if !strings.Contains(want, "of type ") || !strings.Contains(want, c.oldType) {
			t.Fatalf("%s: the old types' error is %q, want it to name %s", c.settings, want, c.oldType)
		}
		settings := func(string) ([]byte, error) { return []byte(c.settings), nil }
		in := []byte(`{"tool_name": "Edit", "tool_input": {"file_path": "/tasks/feat/backend/a.go"}, "cwd": "/tasks/feat"}`)
		got := permissions.Route("PreToolUse", in, []permissions.RepoDir{{Name: "backend", Dir: "/tasks/feat/backend"}}, settings)
		if len(got) != 1 || got[0].Error != want {
			t.Errorf("%s: Route = %+v; want backend with %q", c.settings, got, want)
		}
		if len(got) == 1 && strings.Contains(got[0].Error, "permissions.") {
			t.Errorf("%s: the error %q names permissions' types", c.settings, got[0].Error)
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
	return strings.ReplaceAll(err.Error(), "permissions_test.", "taskhook.")
}
