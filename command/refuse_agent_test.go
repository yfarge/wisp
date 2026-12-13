package command

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-policy/policy"
)

// The policy keys every check names, read from wisp's source: the
// refuseAgent(by, resource, action, facts) calls in this package, and the
// check.Check(ctx, resource, action, facts) calls anywhere, by whatever
// name a file imports check as. Each must name a rule in the policy file
// by string literals, and every rule must be named by some check. A typo
// would otherwise let agents through silently.
func TestRefuseAgentCallsMatchPolicy(t *testing.T) {
	p, err := policy.Load()
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	used := map[string]bool{}
	err = filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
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

func TestRefuseAgentRefusesAgentsOnly(t *testing.T) {
	refusal := func(by actor.Actor, f policycheck.Facts) string {
		if err := refuseAgent(by, "task", "archive", f); err != nil {
			return err.Error()
		}
		return ""
	}
	agentOfP := actor.Actor{Kind: actor.Agent, TaskID: "P", Scope: actor.Scope{Tasks: []string{"P", "C"}}}
	const want = "agents can't archive a task: it stops every agent in the task; ask the user"
	for _, c := range []struct {
		name string
		by   actor.Actor
		f    policycheck.Facts
		want string
	}{
		{"an agent, its own task", agentOfP, policycheck.Facts{Task: "P"}, want},
		{"an agent, its sub task", agentOfP, policycheck.Facts{Task: "C"}, ""},
		{"an agent, no target", agentOfP, policycheck.Facts{}, want},
		{"the user", actor.Actor{Kind: actor.User}, policycheck.Facts{Task: "P"}, ""},
	} {
		if got := refusal(c.by, c.f); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if c.want != "" {
			err := refuseAgent(c.by, "task", "archive", c.f)
			var r *policycheck.Refusal
			if !errors.As(err, &r) {
				t.Errorf("%s: error %v (%T), want a *policycheck.Refusal", c.name, err, err)
			}
			codeErr(t, err, errs.RefusedForAgent, c.want)
		}
	}
}

// Every refusal of an agent goes through the policy file: nothing but
// actor.go asks isAgent, so no command decides on its own to turn an agent
// away. A command that needs the caller's kind reads caller().Kind.
func TestEveryRefusalGoesThroughThePolicy(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name == "actor.go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "isAgent" {
					t.Errorf("%s: isAgent() outside actor.go; use refuseAgent, or caller().Kind", fset.Position(call.Pos()))
				}
			}
			return true
		})
	}
}
