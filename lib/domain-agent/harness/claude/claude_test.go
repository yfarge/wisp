package claude

import (
	"reflect"
	"strings"
	"testing"

	"wisp/lib/domain-session/snapshot"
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

func TestAgentArgsAreTheNearestClaudeAboveTheHook(t *testing.T) {
	procs := []snapshot.Proc{
		{PID: 10, PPID: 1, Args: "-zsh"},
		{PID: 20, PPID: 10, Args: "bash ./nightly.sh"},
		{PID: 30, PPID: 20, Args: "node /opt/homebrew/bin/claude -p summarise"},
		{PID: 40, PPID: 30, Args: "/bin/sh -c ws hook claude SessionStart"},
		{PID: 50, PPID: 10, Args: "claude --model opus"},
		{PID: 60, PPID: 50, Args: "/bin/sh -c ws hook claude SessionStart"},
	}
	owner, args := AgentArgs(40, 10, procs)
	if owner != 20 || strings.Join(args, " ") != "node /opt/homebrew/bin/claude -p summarise" {
		t.Errorf("from a script: owner %d, args %q", owner, args)
	}
	owner, args = AgentArgs(60, 10, procs)
	if owner != 50 || strings.Join(args, " ") != "claude --model opus" {
		t.Errorf("from a pane's claude: owner %d, args %q", owner, args)
	}
	if owner, _ := AgentArgs(60, 99, procs); owner != 0 {
		t.Errorf("not under the pane: owner %d, want 0", owner)
	}
}

func TestUnderPrintRunLooksAtTheNearestClaude(t *testing.T) {
	procs := []snapshot.Proc{
		{PID: 10, PPID: 1, Args: "-zsh"},
		{PID: 50, PPID: 10, Args: "claude --model opus"},
		{PID: 60, PPID: 50, Args: "/bin/sh -c ws hook claude Stop"},
		{PID: 70, PPID: 50, Args: "bash -c claude -p summarise"},
		{PID: 80, PPID: 70, Args: "node /opt/homebrew/bin/claude -p summarise"},
		{PID: 90, PPID: 80, Args: "/bin/sh -c ws hook claude Stop"},
		{PID: 100, PPID: 10, Args: "claude --print hi"},
	}
	for from, want := range map[int]bool{60: false, 90: true, 100: true, 10: false, 999: false} {
		if got := UnderPrintRun(from, procs); got != want {
			t.Errorf("UnderPrintRun(%d) = %v, want %v", from, got, want)
		}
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

// ResumedSession is the conversation a claude command line resumes: the
// value of --resume or -r, "" when it starts a new one or opens the picker.
func TestResumedSessionReadsTheResume(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--resume", "abc", "--model", "opus"}, "abc"},
		{[]string{"claude", "-r", "abc"}, "abc"},
		{[]string{"claude", "--resume=abc"}, "abc"},
		{[]string{"node", "/x/claude", "--resume", "abc"}, "abc"},
		{[]string{"claude", "--resume", "--model", "opus"}, ""}, // the picker
		{[]string{"claude", "--resume"}, ""},
		{[]string{"claude", "--model", "opus"}, ""},
		{[]string{"claude", "--session-id", "abc"}, ""}, // a new conversation, named
	} {
		if got := ResumedSession(c.args); got != c.want {
			t.Errorf("ResumedSession(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}
