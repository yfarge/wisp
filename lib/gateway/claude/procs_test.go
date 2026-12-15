package claude

import (
	"strings"
	"testing"

	"wisp/lib/common/proc"
)

func TestAgentArgsAreTheNearestClaudeAboveTheHook(t *testing.T) {
	procs := []proc.Proc{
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
	procs := []proc.Proc{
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
