package command

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-policy/policy"
)

// refuseAgent calls must name a rule in the policy file by string literals
// (its second and third arguments), and every rule must be named by some
// call. A typo would otherwise let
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
			if len(call.Args) != 4 {
				t.Errorf("%s: refuseAgent wants (by, resource, action, facts)", pos)
				return true
			}
			var args []string
			for _, a := range call.Args[1:3] {
				lit, ok := a.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s: refuseAgent's resource and action must be string literals", pos)
					return true
				}
				s, _ := strconv.Unquote(lit.Value)
				args = append(args, s)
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
	refused := func(by actor.Actor, f policycheck.Facts) (msg string) {
		onFatal = func(m string) { panic(m) }
		defer func() { msg, _ = recover().(string) }()
		refuseAgent(by, "task", "archive", f)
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
		if got := refused(c.by, c.f); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
