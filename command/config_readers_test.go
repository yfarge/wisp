package command

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// rootConfigReaders are the functions that may still name the root config
// package's Load, LoadFromPath or Config. Every other command function
// that needs config takes the section it uses (a domain's config type),
// from loadConfig.
//
// The last group are 7b-5's: they still open the store (main_store_test.go's
// storeCallers, and openStore's legacy import), and 7b-5 empties it the same
// way.
var rootConfigReaders = []string{
	"loadConfig",
	"RunInstallHooks",
	"runInstallHooks",
	"RunTmuxInit",
	"newPicker", // the picker's key binding
	// 7b-5:
	"RunPurge",
	"openStore",
	"RunSetup",
	"RunPrune",
	"RunResume",
}

// TestRootConfigIsOnlyReadBy walks command's non-test files and fails for
// each function that names config.Load, config.LoadFromPath or
// config.Config and isn't on rootConfigReaders.
func TestRootConfigIsOnlyReadBy(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		local := ""
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == "wisp/config" {
				local = "config"
				if imp.Name != nil {
					local = imp.Name.Name
				}
			}
		}
		if local == "" {
			continue
		}
		for _, d := range f.Decls {
			var owner string
			switch d := d.(type) {
			case *ast.FuncDecl:
				owner = d.Name.Name
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if v, ok := s.(*ast.ValueSpec); ok && len(v.Names) > 0 {
						owner = v.Names[0].Name
					}
				}
			}
			if slices.Contains(rootConfigReaders, owner) {
				continue
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == local {
					switch sel.Sel.Name {
					case "Load", "LoadFromPath", "Config":
						bad = append(bad, fset.Position(sel.Pos()).String()+": "+owner+" names config."+sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Error(b)
	}
}
