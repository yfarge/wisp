package policy

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The policy keys every check names, read from wisp's source: the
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
	used := map[string]bool{}
	for key, at := range checkKeys(t, repoRoot(t)) {
		if _, ok := p[key]; !ok && !unlisted[key] {
			for _, pos := range at {
				t.Errorf("%s: a check names %s, which is no rule in policy.yaml", pos, key)
			}
		}
		used[key] = true
	}
	for key := range p {
		if !used[key] {
			t.Errorf("policy rule %s is checked by no check.Check or check.CheckActor call", key)
		}
	}
}

// checkKeys are the policy keys (resource/action) the checks in the Go
// files under root name, each with where they name it. A check whose
// resource and action aren't string literals fails t. It skips testdata,
// prototype, and every folder whose name starts with a dot.
func checkKeys(t *testing.T, root string) map[string][]token.Position {
	t.Helper()
	fset := token.NewFileSet()
	keys := map[string][]token.Position{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// A dot-folder: see TestCheckKeysSkipsDotFolders.
			if d.Name() == "testdata" || d.Name() == "prototype" || (path != root && strings.HasPrefix(d.Name(), ".")) {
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
			if fun, ok := call.Fun.(*ast.SelectorExpr); ok {
				if x, ok := fun.X.(*ast.Ident); ok && checkName != "" && x.Name == checkName && (fun.Sel.Name == "Check" || fun.Sel.Name == "CheckActor") {
					name = checkName + "." + fun.Sel.Name
				}
			}
			if name == "" {
				return true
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
			keys[key] = append(keys[key], pos)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// The walk skips a folder whose name starts with a dot. Go builds nothing
// in one, and one may hold another checkout of wisp: Claude Code puts its
// worktrees in .claude/worktrees, whose checks would be read as this
// one's.
func TestCheckKeysSkipsDotFolders(t *testing.T) {
	root := t.TempDir()
	const src = "package p\n\nimport \"wisp/lib/domain-platform-policy/check\"\n\nfunc f() { _ = check.Check(nil, %q, %q, check.Facts{}) }\n"
	for dir, key := range map[string][2]string{
		filepath.Join(root, "lib", "p"):                                  {"task", "remove"},
		filepath.Join(root, ".claude", "worktrees", "other", "lib", "p"): {"task", "gone"},
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "p.go"), fmt.Appendf(nil, src, key[0], key[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := slices.Sorted(maps.Keys(checkKeys(t, root)))
	if !slices.Equal(got, []string{"task/remove"}) {
		t.Errorf("checkKeys = %q, want only task/remove: .claude's isn't wisp's", got)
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
