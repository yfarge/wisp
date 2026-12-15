package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The policy keys every check names, read from wisp's source: the
// refuseAgent(by, resource, action, facts) calls, and the
// check.Check(ctx, resource, action, facts) and check.CheckActor(by,
// resource, action, facts) calls anywhere, by whatever name a file imports
// check as. Each must name a rule in the policy file by string literals,
// and every rule must be named by some check. A typo would otherwise let
// agents through silently. The walk starts at the folder that holds
// go.mod, so it finds the calls wherever their code lives.
func TestRefuseAgentCallsMatchPolicy(t *testing.T) {
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	root := repoRoot(t)
	fset := token.NewFileSet()
	used := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "prototype":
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
		checkName := importName(f, "wisp/lib/domain-platform-policy/check")
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				if fun.Name == "refuseAgent" {
					name = "refuseAgent"
				}
			case *ast.SelectorExpr:
				if x, ok := fun.X.(*ast.Ident); ok && checkName != "" && x.Name == checkName && (fun.Sel.Name == "Check" || fun.Sel.Name == "CheckActor") {
					name = checkName + "." + fun.Sel.Name
				}
			}
			if name == "" || (strings.HasSuffix(name, ".CheckActor") && filepath.Base(path) == "actor.go") {
				return true // refuseAgent itself passes on what its callers name
			}
			pos := fset.Position(call.Pos())
			if len(call.Args) != 4 {
				t.Errorf("%s: %s wants 4 arguments: the caller, resource, action and facts", pos, name)
				return true
			}
			var args []string
			for _, a := range call.Args[1:3] {
				lit, ok := a.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s: %s's resource and action must be string literals", pos, name)
					return true
				}
				s, _ := strconv.Unquote(lit.Value)
				args = append(args, s)
			}
			key := args[0] + "/" + args[1]
			if _, ok := p[key]; !ok && !unlisted[key] {
				t.Errorf("%s: %s(%q, %q) names no rule in policy.yaml", pos, name, args[0], args[1])
			}
			used[key] = true
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key := range p {
		if !used[key] {
			t.Errorf("policy rule %s is checked by no refuseAgent or check.Check call", key)
		}
	}
}

// unlisted are the keys a check names that the policy file leaves out on
// purpose: every caller may do them. Starting a task is in the scope table
// for every agent (Decision 15).
var unlisted = map[string]bool{"task/create": true}

// repoRoot is the nearest folder above this test's that holds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's folder")
		}
		dir = parent
	}
}

// importName is the name f imports path as, or "" when it doesn't.
func importName(f *ast.File, path string) string {
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p != path {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return path[strings.LastIndex(path, "/")+1:]
	}
	return ""
}
