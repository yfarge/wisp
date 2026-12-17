package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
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
	"resume":  scopedInWispd, // --all is user only: it resumes every task
	"setup":   scopedInWispd, // --wait reads
	// The setup window's process: wispd checks the run's task.
	"_setup": scopedInWispd,
	"about":  scopedInWispd,
	"done":   scopedInWispd,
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
	// It lists what wispd plans, and posts each answer's archive or remove
	// to wispd, which checks it as the caller.
	"prune": open,
	// It only empties the trash a checked add or remove filled; wispd's
	// purge chore runs it, at its start, hourly and after a remove.
	"_purge": open,
	// It writes only wisp's own fixed hooks and keys, again and again;
	// refusing it would break tmux starting on a server started under
	// Claude Code.
	"tmux-init": open,
	// Claude Code's hooks run these as the agent, and they change only
	// pane status and what's recorded about the agent and its pane. Stage
	// 7's caller check scopes them.
	"pane":        open,
	"hook":        open,
	"_hook":       open,
	"snapshot":    open,
	"status-line": open,
	// launchd runs it; it opens no database and answers only health and
	// version.
	"_daemon": open,
	// It only runs a command, with a token when wispd gives one; wispd
	// refuses an agent the token (agent/start), and the command runs
	// without one.
	"agent": open,
}

// appSources are the apps whose functions calls reads, by the prefix
// their names take in it, and their folders, each read with every folder
// below it: each app main.go runs a command in, as <package>.<name>, this
// one (cli.) among them. A package below an app takes its import path
// under wisp/apps/ as its prefix (picker/pick.). A command main.go runs in
// a package not here fails TestEveryCommandHasAClass: its class couldn't
// be checked.
var appSources = map[string]string{
	"cli.":    ".",
	"picker.": filepath.Join("..", "picker"),
	"hooks.":  filepath.Join("..", "hooks"),
	"wispd.":  filepath.Join("..", "wispd"),
}

// mainCommands reads the switch in main.go's run: each command name and
// the function it calls in an app main.go imports (from wisp/apps/), as
// <package>.<name>; "" for none. It fails on an app main.go imports
// whose source appSources doesn't name.
func mainCommands(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// prefixes are the packages a command may run in, by their name in
	// main.go: each app.
	prefixes := map[string]string{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		name := filepath.Base(path)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if strings.HasPrefix(path, "wisp/apps/") {
			prefixes[name] = filepath.Base(path) + "."
			if _, ok := appSources[filepath.Base(path)+"."]; !ok {
				t.Errorf("main.go imports %s, whose source this test doesn't read: add it to appSources", path)
			}
		}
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
					if x, ok := sel.X.(*ast.Ident); ok {
						if prefix, ok := prefixes[x.Name]; ok {
							run = prefix + sel.Sel.Name
						}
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

// calls maps each function in appSources, its name with its package's
// prefix, to the functions it calls by name (with their package's prefix,
// in its own package or another of the apps'), and to policycheck.Check
// and policycheck.CheckActor, the policy's checks. Every function is in
// it, those that call nothing too.
func calls(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	fset := token.NewFileSet()
	for prefix, dir := range appSources {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			p := prefix
			if rel != "." {
				p = strings.TrimSuffix(prefix, ".") + "/" + filepath.ToSlash(rel) + "."
			}
			callsIn(t, fset, path, p, out)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// policyCheck is the import path of the policy's checks.
const policyCheck = "wisp/lib/domain-platform-policy/check"

// callsIn adds the calls of the functions in dir's Go files to out, each
// function's name with prefix before it. A call in its own package takes
// prefix too; one of another package of the apps takes its import path
// under wisp/apps/ (cli., picker/pick.).
func callsIn(t *testing.T, fset *token.FileSet, dir, prefix string, out map[string][]string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// imports are the packages this file names, by their name in it:
		// policycheck for the policy's checks, or an app's prefix.
		imports := map[string]string{}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			local := filepath.Base(path)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			switch {
			case path == policyCheck:
				imports[local] = "policycheck."
			case strings.HasPrefix(path, "wisp/apps/"):
				imports[local] = strings.TrimPrefix(path, "wisp/apps/") + "."
			}
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			from := prefix + fn.Name.Name
			if _, ok := out[from]; !ok {
				out[from] = nil
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					out[from] = append(out[from], prefix+fun.Name)
				case *ast.SelectorExpr:
					x, ok := fun.X.(*ast.Ident)
					if !ok {
						break
					}
					switch pkg := imports[x.Name]; {
					case pkg == "policycheck." && (fun.Sel.Name == "Check" || fun.Sel.Name == "CheckActor"):
						out[from] = append(out[from], pkg+fun.Sel.Name)
					case pkg != "" && pkg != "policycheck.":
						out[from] = append(out[from], pkg+fun.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

// reaches reports whether from calls to, directly or through its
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
		if _, ok := graph[run]; run != "" && !ok {
			t.Errorf("wisp %s runs %s, which this test didn't read: is its package in appSources?", name, run)
		}
		class, ok := commandClass[name]
		if !ok {
			t.Errorf("wisp %s has no class in commandClass: read, scoped, user only or open", name)
			continue
		}
		checks := run != "" && reaches(graph, run, "policycheck.Check", "policycheck.CheckActor")
		switch class {
		case scoped, userOnly:
			if !checks {
				t.Errorf("wisp %s is %s, but %s never asks the policy (policycheck.Check or policycheck.CheckActor)", name, class, run)
			}
		case scopedInWispd:
			if checks || !reaches(graph, run, "cli.daemon") {
				t.Errorf("wisp %s is %s, but %s asks the policy itself or never reaches wispd (cli.daemon)", name, class, run)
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

// calls reads every folder of each app, its packages below it too, so a
// command whose policy check is in one of them is seen to ask it.
func TestCallsReadsEveryFolderOfTheApps(t *testing.T) {
	graph := calls(t)
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if !declaresAFunction(t, path) {
			return nil
		}
		rel, err := filepath.Rel("..", path)
		if err != nil {
			return err
		}
		prefix := filepath.ToSlash(rel) + "."
		if !slices.ContainsFunc(slices.Collect(maps.Keys(graph)), func(fn string) bool { return strings.HasPrefix(fn, prefix) }) {
			t.Errorf("calls read no function of apps/%s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// declaresAFunction reports whether a Go file in dir, not a test's,
// declares a function that isn't a method.
func declaresAFunction(t *testing.T, dir string) bool {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				return true
			}
		}
	}
	return false
}
