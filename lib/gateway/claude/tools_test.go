package claude

import "testing"

// Only a tool event for a file tool or Bash may be about a repo.
func TestMayTargetOnlyFileToolsAndBash(t *testing.T) {
	for _, c := range []struct {
		event, in string
		want      bool
	}{
		{"PreToolUse", `{"tool_name": "Edit"}`, true},
		{"PostToolUse", `{"tool_name": "Bash"}`, true},
		{"PreToolUse", `{"tool_name": "Grep"}`, true},
		{"PreToolUse", `{"tool_name": "WebFetch"}`, false},
		{"PreToolUse", `{"tool_name": "mcp__files__read"}`, false},
		{"UserPromptSubmit", `{"tool_name": "Bash"}`, false},
		{"PreToolUse", `not json`, false},
	} {
		if got := MayTarget(c.event, []byte(c.in)); got != c.want {
			t.Errorf("MayTarget(%s, %s) = %v, want %v", c.event, c.in, got, c.want)
		}
	}
}

// A file tool's path is under its own key; Bash and other tools have none.
func TestPathKeyIsTheKeyOfAFileToolsPath(t *testing.T) {
	for tool, want := range map[string]string{
		"Read": "file_path", "Edit": "file_path", "NotebookEdit": "notebook_path",
		"Grep": "path", "LS": "path", "Bash": "", "WebFetch": "",
	} {
		if got := PathKey(tool); got != want {
			t.Errorf("PathKey(%s) = %q, want %q", tool, got, want)
		}
	}
}
