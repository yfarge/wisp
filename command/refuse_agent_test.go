package command

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/domain-platform-policy/policy"
)

// refuseAgent calls must name a rule in the policy file by string literals,
// and every rule must be named by some call. A typo would otherwise let
// agents through silently.
func TestRefuseAgentCallsMatchPolicy(t *testing.T) {
	p, err := policy.Load()
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "refuseAgent" {
				return true
			}
			pos := fset.Position(call.Pos())
			var args []string
			for _, a := range call.Args {
				lit, ok := a.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s: refuseAgent arguments must be string literals", pos)
					return true
				}
				s, _ := strconv.Unquote(lit.Value)
				args = append(args, s)
			}
			if len(args) != 2 {
				t.Errorf("%s: refuseAgent wants (resource, action)", pos)
				return true
			}
			key := args[0] + "/" + args[1]
			if _, ok := p[key]; !ok {
				t.Errorf("%s: refuseAgent(%q, %q) names no rule in policy.yaml", pos, args[0], args[1])
			}
			used[key] = true
			return true
		})
	}
	for key := range p {
		if !used[key] {
			t.Errorf("policy rule %s is used by no refuseAgent call", key)
		}
	}
}

func TestRefuseAgentRefusesAgentsOnly(t *testing.T) {
	old := onFatal
	t.Cleanup(func() { onFatal = old })
	refused := func() (msg string) {
		onFatal = func(m string) { panic(m) }
		defer func() { msg, _ = recover().(string) }()
		refuseAgent("task", "archive")
		return ""
	}
	t.Setenv("CLAUDECODE", "1")
	if got := refused(); got != "agents can't archive a task: it stops every agent in the task; ask the user" {
		t.Errorf("agent: got %q", got)
	}
	t.Setenv("CLAUDECODE", "")
	if got := refused(); got != "" {
		t.Errorf("user: got %q, want no refusal", got)
	}
}
