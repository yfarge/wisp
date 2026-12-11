package command

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-policy/policy"
)

// notYetCalled are rules the file has before the command that checks them
// exists: the wisp workflow commands come later in stage 6. A rule there
// that a call names fails, so the list empties as the commands land.
var notYetCalled = map[string]bool{
	"workflow/resume":  true,
	"workflow/cancel":  true,
	"workflow/abandon": true,
	"workflow/run":     true,
}

// refuseAgent calls must name a rule in the policy file by string literals
// (its second and third arguments), and every rule must be named by some
// call, or be in notYetCalled. A typo would otherwise let agents through
// silently.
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
		switch {
		case notYetCalled[key] && used[key]:
			t.Errorf("policy rule %s is used by a refuseAgent call; take it out of notYetCalled", key)
		case !notYetCalled[key] && !used[key]:
			t.Errorf("policy rule %s is used by no refuseAgent call", key)
		}
	}
	for key := range notYetCalled {
		if _, ok := p[key]; !ok {
			t.Errorf("notYetCalled names %s, which policy.yaml doesn't have", key)
		}
	}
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
