package claude

import (
	"reflect"
	"strings"
	"testing"
)

func TestClaudeResumeKeepsOnlySessionShapingFlags(t *testing.T) {
	cases := []struct {
		args []string
		want []string
		ok   bool
	}{
		{[]string{"claude"}, []string{"claude", "--resume", "S"}, true},
		{
			[]string{"/Users/me/.local/bin/claude", "--model", "opus", "--continue", "--permission-mode=plan", "--verbose", "fix the bug"},
			[]string{"claude", "--resume", "S", "--model", "opus", "--permission-mode=plan"}, true,
		},
		{
			[]string{"claude", "--resume", "OLD", "--add-dir", "/a", "--add-dir", "/b", "--dangerously-skip-permissions", "--session-id", "X"},
			[]string{"claude", "--resume", "S", "--add-dir", "/a", "--add-dir", "/b", "--dangerously-skip-permissions"}, true,
		},
		{[]string{"claude", "--effort", "high", "--mcp-config", "m.json", "--settings", "s.json", "--plugin-dir", "p"},
			[]string{"claude", "--resume", "S", "--effort", "high", "--mcp-config", "m.json", "--settings", "s.json", "--plugin-dir", "p"}, true},
		{[]string{"claude", "-p", "summarise"}, nil, false},
		{[]string{"claude", "--print", "x"}, nil, false},
	}
	for _, c := range cases {
		got, ok := ClaudeResume(c.args, "S")
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClaudeResume(%q) = %q, %v; want %q, %v", c.args, got, ok, c.want, c.ok)
		}
	}
}

// -r and --resume take a value only when one follows (with none, claude
// shows its conversation picker), and --add-dir and --mcp-config take
// every value up to the next flag.
func TestClaudeResumeReadsOptionalAndRepeatedValues(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"claude", "-r", "--model", "opus"}, []string{"claude", "--resume", "S", "--model", "opus"}},
		{[]string{"claude", "--resume", "--dangerously-skip-permissions"}, []string{"claude", "--resume", "S", "--dangerously-skip-permissions"}},
		{[]string{"claude", "-r", "OLD", "--model", "opus"}, []string{"claude", "--resume", "S", "--model", "opus"}},
		{[]string{"claude", "--add-dir", "/a", "/b", "--model", "opus"}, []string{"claude", "--resume", "S", "--add-dir", "/a", "/b", "--model", "opus"}},
		{[]string{"claude", "--mcp-config", "a.json", "b.json"}, []string{"claude", "--resume", "S", "--mcp-config", "a.json", "b.json"}},
	}
	for _, c := range cases {
		if got, _ := ClaudeResume(c.args, "S"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClaudeResume(%q) = %q; want %q", c.args, got, c.want)
		}
	}
}

func TestWithoutResumeDropsTheResume(t *testing.T) {
	got := WithoutResume([]string{"claude", "--resume", "S", "--model", "opus"})
	if !reflect.DeepEqual(got, []string{"claude", "--model", "opus"}) {
		t.Errorf("WithoutResume = %q", got)
	}
}

// Claudes started before the hooks: the 5-second check builds their resume
// command from the running process's command line.
func TestClaudeResumeFromARunningClaudesCommandLine(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--permission-mode=auto"}, "claude --resume s1 --permission-mode=auto"},
		{[]string{"claude", "--resume"}, "claude --resume s1"}, // the conversation picker
		{[]string{"claude", "--resume", "old"}, "claude --resume s1"},
		{[]string{"claude", "-c"}, "claude --resume s1"},
	}
	for _, c := range cases {
		got, ok := ClaudeResume(c.args, "s1")
		if !ok || strings.Join(got, " ") != c.want {
			t.Errorf("ClaudeResume(%v) = %v, %v; want %s", c.args, got, ok, c.want)
		}
	}
}
