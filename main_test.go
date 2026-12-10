package main

import (
	"slices"
	"strings"
	"testing"
)

// The Usage block says what each command takes, as its own usage does.
func TestUsageMatchesTheCommands(t *testing.T) {
	for _, want := range []string{
		"  wisp add <name> [base-ref] [--repos a,b] [--about \"<outcome>\"] [--brief <file>] [--no-attach]\n",
		"  wisp about [<task>] \"<outcome>\" | --clear\n",
		"  wisp resume <task> [--no-attach] | --all [--no-attach]\n",
		"  wisp info [<task>[/<repo>]]\n",
		"  wisp completion <zsh|bash>\n",
		"  wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]\n",
	} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q", want)
		}
	}
}

func TestVerboseIsWispsOnlyBeforeDashDash(t *testing.T) {
	args, verbose := takeVerbose([]string{"pane", "set-resume", "-v", "--", "myagent", "-v", "--resume", "x"})
	if !verbose {
		t.Error("-v before -- isn't taken")
	}
	if want := []string{"pane", "set-resume", "--", "myagent", "-v", "--resume", "x"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
}

// The word "workspace" is retired: a task holds worktrees of repos.
func TestNoUserFacingTextSaysWorkspace(t *testing.T) {
	if strings.Contains(strings.ToLower(usage), "workspace") {
		t.Error("wisp's help says workspace")
	}
}

// wisp _daemon is what launchd runs, not a command you type.
func TestDaemonIsHidden(t *testing.T) {
	if strings.Contains(usage, "_daemon") {
		t.Error("usage mentions _daemon")
	}
	if !background["_daemon"] {
		t.Error("_daemon isn't a background command")
	}
}

// wisp _daemon opens no database and must not exit before it serves, so it
// doesn't move ws's old state, which can os.Exit(0) on a failed move.
func TestOnlyTheDaemonSkipsMovingWsState(t *testing.T) {
	if movesWsState([]string{"_daemon"}) {
		t.Error("wisp _daemon moves ws's state")
	}
	for _, args := range [][]string{nil, {"list"}, {"_hook"}, {"daemon", "status"}} {
		if !movesWsState(args) {
			t.Errorf("wisp %q doesn't move ws's state", args)
		}
	}
}
