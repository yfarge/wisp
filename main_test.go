package main

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/errs"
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

// wisp _daemon opens no database and must not stop before it serves, so it
// doesn't move ws's old state, which ends a background command quietly on a
// failed move.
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

// stubMove replaces the move from ws's state for the test: the real one
// reads $HOME.
func stubMove(t *testing.T, err error) {
	t.Helper()
	saved := moveFromWs
	moveFromWs = func(bool) error { return err }
	t.Cleanup(func() { moveFromWs = saved })
}

func TestRunWithNoArgumentsPrintsUsage(t *testing.T) {
	stubMove(t, nil)
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb); code != 0 {
		t.Errorf("run() = %d, want 0", code)
	}
	if out.String() != usage {
		t.Errorf("stdout = %q, want the usage", out.String())
	}
	if errb.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", errb.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	stubMove(t, nil)
	var out, errb bytes.Buffer
	if code := run([]string{"bogus"}, &out, &errb); code != 1 {
		t.Errorf("run(bogus) = %d, want 1", code)
	}
	if want := "unknown command: bogus\n\n"; errb.String() != want {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}
	if out.String() != usage {
		t.Errorf("stdout = %q, want the usage", out.String())
	}
}

// A background command stops quietly when ws's state can't be moved; a
// command you typed says why.
func TestAFailedWsMoveStopsQuietlyInTheBackground(t *testing.T) {
	stubMove(t, errors.New("m"))
	for _, args := range [][]string{{"status-line"}, {"hook", "claude", "Stop"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 || out.Len() != 0 || errb.Len() != 0 {
			t.Errorf("run(%q) = %d, wrote %q and %q; want 0 and nothing", args, code, out.String(), errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := run([]string{"list"}, &out, &errb); code != 1 || errb.String() != "wisp: m\n" {
		t.Errorf("run(list) = %d, stderr %q; want 1 and %q", code, errb.String(), "wisp: m\n")
	}
}

// A bug in a status hook must not block Claude: Go exits 2 on a panic,
// which Claude Code reads as "block" (Decision 11).
func TestAPanicInAHookExitsZero(t *testing.T) {
	var errb bytes.Buffer
	if code := guardHook(func() error { panic("boom") }, &errb); code != 0 {
		t.Errorf("guardHook(panic) = %d, want 0", code)
	}
	if !strings.HasPrefix(errb.String(), "wisp: panic: boom\n") {
		t.Errorf("stderr = %q, want it to start with %q", errb.String(), "wisp: panic: boom\n")
	}
	errb.Reset()
	if code := guardHook(func() error { return errs.UsageText("u") }, &errb); code != 1 || errb.String() != "u\n" {
		t.Errorf("guardHook(usage) = %d, wrote %q; want 1 and %q", code, errb.String(), "u\n")
	}
}

// main.go exits in one place: main, with run's code.
func TestOnlyRunExits(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var in []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Exit" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" {
					in = append(in, fn.Name.Name)
				}
			}
			return true
		})
	}
	if !slices.Equal(in, []string{"main"}) {
		t.Errorf("os.Exit is called in %q; want once, in main", in)
	}
}
