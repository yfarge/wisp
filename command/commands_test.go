package command

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Command classes: what an agent may do with each command wisp runs.
const (
	read     = "read"      // changes nothing
	scoped   = "scoped"    // follows the scope table: an agent acts only on its task and its sub tasks
	userOnly = "user only" // refuses every agent
	open     = "open"      // changes state, open to agents by design; the comment says why
	// scoped as scoped is, by wispd: the command posts to wispd (daemon),
	// which checks the policy as the caller, and asks nothing itself.
	scopedInWispd = "scoped in wispd"
)

// commandClass classes every command in main.go's switch, so a new
// command must be put in one.
var commandClass = map[string]string{
	"add":     scopedInWispd,
	"remove":  scopedInWispd,
	"archive": scopedInWispd,
	"rename":  scopedInWispd,
	"resume":  scoped, // --all is user only: it resumes every task
	"setup":   scoped, // --run too, by the run's task
	"about":   scopedInWispd,
	"done":    scopedInWispd,
	// wisp starts it, once it has checked the run, without an agent's
	// variables; an agent may not run it itself.
	"_run": userOnly,
	// list and show read; an agent may resume or cancel only its own
	// task's runs, and never abandon one.
	"workflow": scoped,

	"migrate":       userOnly,
	"pick":          userOnly, // prefix + s runs it as you (--serve drops actor.AgentVars)
	"jump":          userOnly, // prefix + N runs it as you (env -u each of actor.AgentVars)
	"db":            userOnly,
	"import":        userOnly,
	"install-hooks": userOnly,
	"daemon":        userOnly, // install and uninstall; status and logs read. 7b moves its check into the policy file

	"list":       read,
	"info":       read,
	"explain":    read,
	"doctor":     read, // reports what wispd knows; changes nothing
	"completion": read,
	"help":       read,
	"--help":     read,
	"-h":         read,

	// It names only the agent's own conversation.
	"title": open,
	// Each answer runs archive or remove as a child, which the scope table
	// checks.
	"prune": open,
	// It only empties the trash a checked add or remove filled; add and
	// remove start it, an agent's add as that agent.
	"_purge": open,
	// It writes only wisp's own fixed hooks and keys, again and again;
	// refusing it would break tmux starting on a server started under
	// Claude Code.
	"tmux-init": open,
	// Claude Code's hooks run these as the agent, and they change only
	// pane status and what's recorded about the agent and its pane. Stage
	// 7's caller check scopes them.
	"pane":         open,
	"hook":         open,
	"_hook":        open,
	"_watch-agent": open,
	"snapshot":     open,
	"status-line":  open,
	// launchd runs it; it opens no database and answers only health and
	// version.
	"_daemon": open,
	// It only runs a command, with a token when wispd gives one; wispd
	// refuses an agent the token (agent/start), and the command runs
	// without one.
	"agent": open,
}

// mainCommands reads the switch in main.go's run: each command name and
// the command package function it calls, "" for none.
func mainCommands(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmds := map[string]string{}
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
			run := ""
			ast.Inspect(&ast.BlockStmt{List: cc.Body}, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && run == "" {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "command" {
						run = sel.Sel.Name
					}
				}
				return true
			})
			for _, e := range cc.List {
				if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					name, _ := strconv.Unquote(lit.Value)
					cmds[name] = run
				}
			}
			return true
		})
	}
	if len(cmds) == 0 {
		t.Fatal("found no commands in main.go")
	}
	return cmds
}

// calls maps each function in this package to the functions it calls by
// name, and to policycheck.Check, the policy's check with the caller in a
// context.
func calls(t *testing.T) map[string][]string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	fset := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					out[fn.Name.Name] = append(out[fn.Name.Name], fun.Name)
				case *ast.SelectorExpr:
					if x, ok := fun.X.(*ast.Ident); ok && x.Name == "policycheck" && fun.Sel.Name == "Check" {
						out[fn.Name.Name] = append(out[fn.Name.Name], "policycheck.Check")
					}
					if x, ok := fun.X.(*ast.Ident); ok && x.Name == "policycheck" && fun.Sel.Name == "CheckActor" {
						out[fn.Name.Name] = append(out[fn.Name.Name], "policycheck.CheckActor")
					}
				}
				return true
			})
		}
	}
	return out
}

// reaches reports whether from calls to, directly or through this
// package's functions.
func reaches(graph map[string][]string, from string, to ...string) bool {
	seen := map[string]bool{}
	next := []string{from}
	for len(next) > 0 {
		f := next[0]
		next = next[1:]
		if slices.Contains(to, f) {
			return true
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		next = append(next, graph[f]...)
	}
	return false
}

func TestEveryCommandHasAClass(t *testing.T) {
	cmds := mainCommands(t)
	graph := calls(t)
	for name, run := range cmds {
		class, ok := commandClass[name]
		if !ok {
			t.Errorf("wisp %s has no class in commandClass: read, scoped, user only or open", name)
			continue
		}
		checks := run != "" && reaches(graph, run, "refuseAgent", "policycheck.Check", "policycheck.CheckActor")
		switch class {
		case scoped, userOnly:
			if !checks {
				t.Errorf("wisp %s is %s, but %s never asks the policy (refuseAgent, policycheck.Check or policycheck.CheckActor)", name, class, run)
			}
		case scopedInWispd:
			if checks || !reaches(graph, run, "daemon") {
				t.Errorf("wisp %s is %s, but %s asks the policy itself or never reaches wispd (daemon)", name, class, run)
			}
		case read, open:
			if checks {
				t.Errorf("wisp %s is %s, but %s asks the policy: is it %s or %s?", name, class, run, scoped, userOnly)
			}
		}
	}
	for name := range commandClass {
		if _, ok := cmds[name]; !ok {
			t.Errorf("commandClass names %s, which main.go doesn't run", name)
		}
	}
}
