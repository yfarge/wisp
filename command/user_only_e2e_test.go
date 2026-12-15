package command

import (
	"strings"
	"testing"

	"wisp/lib/common/shellquote"
	"wisp/lib/testkit"
)

// Commands only the user runs refuse an agent, wherever it runs, and
// change nothing.
func TestAgentsCantRunUserOnlyCommands(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	claudeDir := s.Path(".claude")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"db", "restore"}, "agents can't restore the database: it replaces every task's records; ask the user"},
		{[]string{"import"}, "agents can't import the old records: it adds records for the user's old worktrees; ask the user"},
		{[]string{"import", "--dry-run"}, "agents can't import the old records: it adds records for the user's old worktrees; ask the user"},
		{[]string{"install-hooks"}, "agents can't install or remove wisp's hooks: it changes the user's Claude Code settings; ask the user"},
		{[]string{"install-hooks", "--remove"}, "agents can't install or remove wisp's hooks: it changes the user's Claude Code settings; ask the user"},
		{[]string{"jump"}, "agents can't jump to the agent waiting longest: it switches the user's terminal; ask the user"},
		{[]string{"pick"}, "agents can't use the picker: the picker switches the user's terminal; ask the user"},
		{[]string{"migrate"}, "agents can't migrate tasks: it moves every task's folders; ask the user"},
		{[]string{"daemon", "install"}, "agents can't install or remove wispd's launch agent: it changes what runs at the user's login; ask the user"},
		{[]string{"daemon", "uninstall"}, "agents can't install or remove wispd's launch agent: it changes what runs at the user's login; ask the user"},
		{[]string{"workflow", "cancel", "aaaaaaaa", "--abandon"}, "agents can't abandon a run: it leaves the work half done; ask the user"},
	} {
		out, err := s.WispWith(asAgent([]string{"CLAUDE_CONFIG_DIR=" + claudeDir}), s.Home, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if testkit.Exists(claudeDir) {
		t.Error("a refused install-hooks wrote Claude Code's settings")
	}
	if !s.HasRecord(s.Path("worktrees/feat/backend")) {
		t.Error("feat's record went")
	}
}

// prefix + N runs jump as you, even on a tmux server started under an
// agent, whose shells would otherwise count as an agent's.
func TestTheJumpKeyRunsAsTheUser(t *testing.T) {
	s := newSandbox(t, "")
	if out, err := s.Wisp(s.Home, "tmux-init"); err != nil {
		t.Fatalf("wisp tmux-init: %v\n%s", err, out)
	}
	binding := s.Tmux("list-keys", "-T", "prefix", "N")
	want := "env -u CLAUDECODE -u AI_AGENT -u WISP_AGENT " + shellquote.Quote(s.Bin) + " jump"
	if !strings.Contains(binding, want) {
		t.Fatalf("prefix + N is %q, want it to run %q", binding, want)
	}
	s.underAnAgentsServer()
	out, err := s.Try(s.Home, "tmux", "-L", s.Sock, "run-shell", want+"; echo exit $?")
	if err != nil || !strings.HasSuffix(out, "exit 0") || strings.Contains(out, "agents can't") {
		t.Errorf("prefix + N's command under a server started under an agent: %v\n%s", err, out)
	}
}

// Claude Code sets CLAUDECODE in the shells it runs, but alone it no
// longer makes an agent: with no token, no AI_AGENT and no Claude between
// wisp and a pane, the caller is you.
func TestClaudecodeAloneIsTheUser(t *testing.T) {
	s := newSandbox(t, "")
	out, err := s.WispWith([]string{"CLAUDECODE=1"}, s.Home, "jump")
	if err != nil || strings.Contains(out, "agents can't") {
		t.Errorf("wisp jump with CLAUDECODE=1: %v, want it run as you\n%s", err, out)
	}
}
