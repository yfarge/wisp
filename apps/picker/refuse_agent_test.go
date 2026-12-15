package picker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// Every refusal of an agent goes through the policy file
// (policycheck.CheckActor with localCaller()): nothing asks an isAgent of
// its own, so neither the picker nor jump decides on its own to turn an
// agent away. Code that needs the caller's kind reads localCaller().Kind.
func TestEveryRefusalGoesThroughThePolicy(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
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
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "isAgent" {
					t.Errorf("%s: isAgent(); use policycheck.CheckActor(localCaller(), …), or localCaller().Kind", fset.Position(call.Pos()))
				}
			}
			return true
		})
	}
}
