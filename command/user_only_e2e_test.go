package command

import (
	"strings"
	"testing"
)

// Commands only the user runs refuse an agent, wherever it runs, and
// change nothing.
func TestAgentsCantRunUserOnlyCommands(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	claudeDir := s.path(".claude")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"_migrate", "x"}, "agents can't move a task to the new layout: it stops the task's session and moves its folders; ask the user"},
		{[]string{"db", "restore"}, "agents can't restore the database: it replaces every task's records; ask the user"},
		{[]string{"import"}, "agents can't import the old records: it adds records for the user's old worktrees; ask the user"},
		{[]string{"import", "--dry-run"}, "agents can't import the old records: it adds records for the user's old worktrees; ask the user"},
		{[]string{"install-hooks"}, "agents can't install or remove wisp's hooks: it changes the user's Claude Code settings; ask the user"},
		{[]string{"install-hooks", "--remove"}, "agents can't install or remove wisp's hooks: it changes the user's Claude Code settings; ask the user"},
		{[]string{"jump"}, "agents can't jump to the agent waiting longest: it switches the user's terminal; ask the user"},
	} {
		out, err := s.wispWith([]string{"CLAUDECODE=1", "CLAUDE_CONFIG_DIR=" + claudeDir}, s.home, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if exists(claudeDir) {
		t.Error("a refused install-hooks wrote Claude Code's settings")
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) {
		t.Error("feat's record went")
	}
}

// prefix + N runs jump as you, even on a tmux server started under Claude
// Code, whose shells would otherwise count as an agent's.
func TestTheJumpKeyRunsAsTheUser(t *testing.T) {
	s := newSandbox(t, "")
	if out, err := s.wisp(s.home, "tmux-init"); err != nil {
		t.Fatalf("wisp tmux-init: %v\n%s", err, out)
	}
	binding := s.tmux("list-keys", "-T", "prefix", "N")
	want := "env -u CLAUDECODE " + shellQuote(s.bin) + " jump"
	if !strings.Contains(binding, want) {
		t.Fatalf("prefix + N is %q, want it to run %q", binding, want)
	}
	s.tmux("set-environment", "-g", "CLAUDECODE", "1")
	out, err := s.try(s.home, "tmux", "-L", s.sock, "run-shell", "env -u CLAUDECODE "+shellQuote(s.bin)+" jump; echo exit $?")
	if err != nil || !strings.HasSuffix(out, "exit 0") || strings.Contains(out, "agents can't") {
		t.Errorf("prefix + N's command under a server with CLAUDECODE: %v\n%s", err, out)
	}
}
