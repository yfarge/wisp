package process

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Calls that start or replace a process, by import path. Only gateway/*
// may make them. deplint already bans os/exec outside the gateways; these
// are the ways to start a process without it.
var processStarters = map[string][]string{
	"syscall": {"Exec", "ForkExec"},
	"os":      {"StartProcess"},
}

// A call can't hide behind an import alias: the check resolves each file's
// import names first.
func TestNoProcessStartOutsideGateway(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			switch {
			case rel == "gateway", rel == "tools", rel == "prototype":
				return filepath.SkipDir
			case strings.HasPrefix(d.Name(), ".") && rel != ".":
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
		for _, v := range violations(f) {
			t.Errorf("%s: %s outside gateway/", fset.Position(v.pos), v.call)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestGuardSeesAliasedAndDotImports(t *testing.T) {
	src := `package x
import (
	sc "syscall"
	"os"
	. "syscall"
)
func f() {
	sc.Exec("a", nil, nil)
	os.StartProcess("a", nil, nil)
	ForkExec("a", nil, nil)
	os.Getwd()
}`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := violations(f)
	want := []string{"syscall.Exec", "os.StartProcess", "syscall.ForkExec"}
	if len(got) != len(want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i].call != w {
			t.Errorf("violation %d = %s, want %s", i, got[i].call, w)
		}
	}
}

type violation struct {
	pos  token.Pos
	call string
}

// violations are f's calls to the functions in processStarters, however
// the package was imported.
func violations(f *ast.File) []violation {
	names := map[string]string{} // local name -> import path
	var dotted []string          // import paths brought in with "."
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if _, watched := processStarters[path]; !watched {
			continue
		}
		switch {
		case imp.Name == nil:
			names[filepath.Base(path)] = path
		case imp.Name.Name == ".":
			dotted = append(dotted, path)
		case imp.Name.Name != "_":
			names[imp.Name.Name] = path
		}
	}
	var out []violation
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			if id, ok := fn.X.(*ast.Ident); ok {
				if path, ok := names[id.Name]; ok && contains(processStarters[path], fn.Sel.Name) {
					out = append(out, violation{fn.Pos(), path + "." + fn.Sel.Name})
				}
			}
		case *ast.Ident:
			for _, path := range dotted {
				if fn.Obj == nil && contains(processStarters[path], fn.Name) {
					out = append(out, violation{fn.Pos(), path + "." + fn.Name})
				}
			}
		}
		return true
	})
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
