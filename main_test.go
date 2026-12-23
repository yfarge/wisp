package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd"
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
		"  wisp doctor\n",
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

// wisp _daemon moves ws's old state itself, before wispd opens the store,
// and says so in its log: run's quiet stop for a background command would
// leave launchd starting a daemon that never says why it ends.
func TestTheDaemonMovesWsStateBeforeItOpensTheStore(t *testing.T) {
	if movesWsState([]string{"_daemon"}) {
		t.Error("run moves ws's state for wisp _daemon, which moves it itself")
	}
	for _, args := range [][]string{nil, {"list"}, {"_hook"}, {"daemon", "status"}} {
		if !movesWsState(args) {
			t.Errorf("wisp %q doesn't move ws's state", args)
		}
	}

	calls := stubMove(t, errors.New("m"))
	var errb bytes.Buffer
	var waits []time.Duration
	code := runDaemon(&errb, func() (wispd.Options, error) {
		opts, err := wispd.DefaultOptions()
		opts.Sleep = func(_ context.Context, d time.Duration) {
			if !strings.Contains(errb.String(), "wispd couldn't start: m") {
				t.Errorf("wisp _daemon waited before it logged why: %q", errb.String())
			}
			waits = append(waits, d)
		}
		return opts, err
	})
	if !slices.Equal(*calls, []bool{false}) {
		t.Errorf("wisp _daemon moved with background = %v, want [false]: its warnings belong in its log", *calls)
	}
	if code != 1 || !strings.Contains(errb.String(), "wispd couldn't start: m") {
		t.Errorf("wisp _daemon = %d, stderr %q; want 1 and the reason in its log", code, errb.String())
	}
	// As wispd does when it can't start: launchd would start it again at once.
	if !slices.Equal(waits, []time.Duration{30 * time.Second}) {
		t.Errorf("wisp _daemon waited %v before it exited, want 30s once", waits)
	}
}

// stubMove replaces the move from ws's state for the test: the real one
// reads $HOME. It also isolates the environment, so that run can't reach
// Tab completion or the real state. The returned slice holds the background
// flag of each move.
func stubMove(t *testing.T, err error) *[]bool {
	t.Helper()
	// t.Setenv restores both at the end; the Unsetenv after it leaves them
	// unset, which is what HandleComplete's LookupEnv needs.
	t.Setenv("COMP_LINE", "")
	t.Setenv("COMP_POINT", "")
	os.Unsetenv("COMP_LINE")
	os.Unsetenv("COMP_POINT")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var calls []bool
	saved := moveFromWs
	moveFromWs = func(background bool) error { calls = append(calls, background); return err }
	t.Cleanup(func() { moveFromWs = saved })
	return &calls
}

// stubTerminal makes run see a terminal, or none, and count the pickers it
// opens, which fail with err.
func stubTerminal(t *testing.T, terminal bool, err error) *int {
	t.Helper()
	opened := 0
	savedAt, savedOpen := atTerminal, openPicker
	atTerminal = func() bool { return terminal }
	openPicker = func() error { opened++; return err }
	t.Cleanup(func() { atTerminal, openPicker = savedAt, savedOpen })
	return &opened
}

func TestRunWithNoArgumentsAtATerminalOpensThePicker(t *testing.T) {
	stubMove(t, nil)
	for _, c := range []struct {
		err  error
		code int
	}{{nil, 0}, {errors.New("m"), 1}} {
		opened := stubTerminal(t, true, c.err)
		var out, errb bytes.Buffer
		if code := run(nil, &out, &errb); code != c.code {
			t.Errorf("run() with the picker returning %v = %d, want %d", c.err, code, c.code)
		}
		if *opened != 1 || out.Len() != 0 {
			t.Errorf("opened %d pickers, printed %q; want 1 and nothing", *opened, out.String())
		}
	}
}

func TestRunWithNoArgumentsPrintsUsage(t *testing.T) {
	stubMove(t, nil)
	stubTerminal(t, false, nil)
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
// command you typed says why. The move is told which kind it is.
func TestAFailedWsMoveStopsQuietlyInTheBackground(t *testing.T) {
	calls := stubMove(t, errors.New("m"))
	for _, c := range []struct {
		args       []string
		background bool
	}{
		{[]string{"status-line"}, true},
		{[]string{"hook", "claude", "Stop"}, true},
		{[]string{"list"}, false},
	} {
		*calls = nil
		var out, errb bytes.Buffer
		code := run(c.args, &out, &errb)
		if !slices.Equal(*calls, []bool{c.background}) {
			t.Errorf("run(%q) moved with background = %v, want [%v]", c.args, *calls, c.background)
		}
		if out.Len() != 0 {
			t.Errorf("run(%q) wrote %q to stdout, want nothing", c.args, out.String())
		}
		if c.background {
			if code != 0 || errb.Len() != 0 {
				t.Errorf("run(%q) = %d, stderr %q; want 0 and nothing", c.args, code, errb.String())
			}
		} else if code != 1 || errb.String() != "wisp: m\n" {
			t.Errorf("run(%q) = %d, stderr %q; want 1 and %q", c.args, code, errb.String(), "wisp: m\n")
		}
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

// exits are the standard library's calls that end the process, by
// package path.
var exits = map[string][]string{
	"os":      {"Exit"},
	"syscall": {"Exit"},
	"log":     {"Fatal", "Fatalf", "Fatalln"},
}

// TestOnlyMainExits parses every non-test .go file in the module, except
// tools/ and prototype/ (programs of their own), testdata/ (which Go
// ignores) and folders starting with ".", and fails on a call to os.Exit,
// syscall.Exit, or the standard library log's Fatal, Fatalf or Fatalln,
// outside main.go's main. It names each by file:line.
//
// It reads only calls written as <package>.<name>, so it can't see an
// exit through a dot import of os, syscall or log, a *log.Logger's
// methods (log.New(…).Fatal, log.Default().Fatalf), or
// golang.org/x/sys/unix.Exit. wisp uses none of these today.
func TestOnlyMainExits(t *testing.T) {
	fset := token.NewFileSet()
	var found []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == "tools" || path == "prototype" || d.Name() == "testdata" || (path != "." && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		// The names this file gives os, syscall and the standard log, so
		// a package of wisp's imported as log isn't taken for it.
		names := map[string]string{}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if _, ok := exits[p]; !ok {
				continue
			}
			name := p
			if imp.Name != nil {
				name = imp.Name.Name
			}
			names[name] = p
		}
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			if path == "main.go" && fn != nil && fn.Recv == nil && fn.Name.Name == "main" {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && slices.Contains(exits[names[x.Name]], sel.Sel.Name) {
					pos := fset.Position(sel.Pos())
					found = append(found, fmt.Sprintf("%s:%d: %s.%s", filepath.ToSlash(pos.Filename), pos.Line, x.Name, sel.Sel.Name))
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("%s: only main.go's main exits; return an error instead", f)
	}
}

// main exits with run's code, and nothing else: TestOnlyMainExits lets
// main exit, so this checks it still passes on run's answer.
func TestMainExitsWithRunsCode(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// isCall reports whether e calls pkg.name, or name when pkg is "".
	isCall := func(e ast.Expr, pkg, name string) (*ast.CallExpr, bool) {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			return call, pkg == "" && fun.Name == name
		case *ast.SelectorExpr:
			x, ok := fun.X.(*ast.Ident)
			return call, ok && x.Name == pkg && fun.Sel.Name == name
		}
		return call, false
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "main" {
			continue
		}
		if len(fn.Body.List) == 1 {
			if stmt, ok := fn.Body.List[0].(*ast.ExprStmt); ok {
				if exit, ok := isCall(stmt.X, "os", "Exit"); ok && len(exit.Args) == 1 {
					if _, ok := isCall(exit.Args[0], "", "run"); ok {
						return
					}
				}
			}
		}
		t.Fatal("main.go's main isn't just os.Exit(run(…))")
	}
	t.Fatal("main.go has no main")
}

// run's "hook" case returns through guardHook, so a panic in a hook exits 0,
// and its "_daemon" case returns runDaemon(stderr)'s code as it is, so launchd sees
// 75 and not 1. A test of guardHook alone wouldn't notice the wiring change.
func TestRunWiresHookAndDaemon(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]*ast.CaseClause{}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, e := range cc.List {
				if lit, ok := e.(*ast.BasicLit); ok && (lit.Value == `"hook"` || lit.Value == `"_daemon"`) {
					cases[strings.Trim(lit.Value, `"`)] = cc
				}
			}
			return true
		})
	}
	// returnedCall is the function a case returns the call of, and the call's
	// argument count; "" if the case is anything else.
	returnedCall := func(cc *ast.CaseClause) (string, int) {
		if cc == nil || len(cc.Body) != 1 {
			return "", 0
		}
		ret, ok := cc.Body[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			return "", 0
		}
		call, ok := ret.Results[0].(*ast.CallExpr)
		if !ok {
			return "", 0
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok {
			return "", 0
		}
		return id.Name, len(call.Args)
	}
	if name, _ := returnedCall(cases["hook"]); name != "guardHook" {
		t.Errorf(`run's "hook" case returns %q's call; want guardHook's`, name)
	}
	if name, n := returnedCall(cases["_daemon"]); name != "runDaemon" || n != 2 {
		t.Errorf(`run's "_daemon" case returns %q with %d arguments; want runDaemon(stderr, wispd.DefaultOptions)`, name, n)
	} else if arg := cases["_daemon"].Body[0].(*ast.ReturnStmt).Results[0].(*ast.CallExpr).Args[1]; types.ExprString(arg) != "wispd.DefaultOptions" {
		t.Errorf(`run's "_daemon" case passes runDaemon %s; want wispd.DefaultOptions`, types.ExprString(arg))
	}
}
