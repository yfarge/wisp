package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// storeCallers are the functions outside wispd that still open the store,
// each with the task that removes it. 7b.39 emptied it: a function that
// opens the store fails TestOnlyWispdOpensTheStore, and so would one on it
// that no longer opens the store. wisp db restore restores through
// sqlite.Restore, outside wispd's runs (7b-5 F14), which is no opener.
var storeCallers = map[string]string{}

// storeFunc is a function of wisp's, as TestOnlyWispdOpensTheStore reads
// it: where it is, whether it gives a *sqlite.Store back, and the
// functions of its package it names.
type storeFunc struct {
	pos        string
	givesStore bool
	opens      bool     // it names sqlite.Open or sqlite.OpenCurrent
	names      []string // the functions and methods it names, its package's and wisp's others', as pkg.Name
}

// Only wispd opens the store (Decision 31). It reads every non-test file outside apps/wispd, the sqlite
// gateway, tools and lib/testkit, test builds' files included. An opener is a function
// that names sqlite.Open or sqlite.OpenCurrent, or another opener, and
// gives a *sqlite.Store back, as openStore does; a caller is
// any other function that names one of them, and so opens the store
// itself. Each caller must be on storeCallers, and each name there a
// caller.
//
// It reads names, not types: a function value or a method of the same
// name counts as a call, so it errs towards finding a caller.
func TestOnlyWispdOpensTheStore(t *testing.T) {
	funcs := map[string]*storeFunc{}
	fset := token.NewFileSet()
	byDir := map[string][]*ast.File{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch {
			// lib/testkit's Sandbox.SQL opens the store for tests only:
			// deplint's "testkit is for tests" keeps it out of the binary.
			case path == "apps/wispd", path == "lib/gateway/sqlite", path == "tools", path == "lib/testkit",
				d.Name() == "testdata", path != "." && strings.HasPrefix(d.Name(), "."):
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
		byDir[filepath.Dir(path)] = append(byDir[filepath.Dir(path)], f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for dir, files := range byDir {
		pkg := filepath.ToSlash(dir)
		if dir == "." {
			pkg = "main"
		}
		readStoreFuncs(fset, pkg, files, funcs)
	}

	_, callers := storeOpeners(funcs)
	for _, name := range slices.Sorted(maps.Keys(callers)) {
		if _, ok := storeCallers[name]; !ok {
			t.Errorf("%s (%s) opens the store: only wispd does (Decision 31)", name, funcs[name].pos)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(storeCallers)) {
		if !callers[name] {
			t.Errorf("%s no longer opens the store: take it off storeCallers (it was %s's)", name, storeCallers[name])
		}
	}
	// With no opener left outside wispd, the walk shows it read wisp's
	// source by the packages it parsed: main and apps/cli, where the
	// commands are. TestStoreOpenersAreFoundAcrossPackages shows the
	// detector finds an opener (7b-5 F15).
	for _, dir := range []string{".", "apps/cli"} {
		if len(byDir[dir]) == 0 {
			t.Errorf("the walk parsed nothing in %s: the test no longer reads wisp's source", dir)
		}
	}
}

// An opener in one package is found from another that calls it: a
// caller in package b of a's exported opener, and of b's own opener that
// calls a's, opens the store as much as one in a.
func TestStoreOpenersAreFoundAcrossPackages(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(src string) *ast.File {
		f, err := parser.ParseFile(fset, "x.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	funcs := map[string]*storeFunc{}
	readStoreFuncs(fset, "lib/a", []*ast.File{parse(`package a
import "wisp/lib/gateway/sqlite"
func Open() (*sqlite.Store, error) { return sqlite.Open("x") }
`)}, funcs)
	readStoreFuncs(fset, "command", []*ast.File{parse(`package command
import (
	db "wisp/lib/gateway/sqlite"
	other "wisp/lib/a"
)
func viaA() { other.Open() }
func mine() (*db.Store, error) { return other.Open() }
func viaMine() { mine() }
func none() { other.Close() }
`)}, funcs)
	openers, callers := storeOpeners(funcs)
	if want := []string{"command.mine", "lib/a.Open"}; !slices.Equal(slices.Sorted(maps.Keys(openers)), want) {
		t.Errorf("openers = %v, want %v", slices.Sorted(maps.Keys(openers)), want)
	}
	if want := []string{"command.viaA", "command.viaMine"}; !slices.Equal(slices.Sorted(maps.Keys(callers)), want) {
		t.Errorf("callers = %v, want %v", slices.Sorted(maps.Keys(callers)), want)
	}
}

// storeOpeners are, of funcs, the openers (functions that open the store,
// or call an opener, and give it back) and the callers (any other that
// opens the store or calls an opener).
func storeOpeners(funcs map[string]*storeFunc) (openers, callers map[string]bool) {
	openers = map[string]bool{}
	for changed := true; changed; {
		changed = false
		for name, f := range funcs {
			if openers[name] || !f.givesStore {
				continue
			}
			if f.opens || slices.ContainsFunc(f.names, func(n string) bool { return openers[n] }) {
				openers[name], changed = true, true
			}
		}
	}
	callers = map[string]bool{}
	for name, f := range funcs {
		if !openers[name] && (f.opens || slices.ContainsFunc(f.names, func(n string) bool { return openers[n] })) {
			callers[name] = true
		}
	}
	return openers, callers
}

// readStoreFuncs adds the functions and methods of one package's files
// to funcs, keyed pkg.Name, pkg being its folder (main for wisp's own):
// methods by their name alone, so a call through any receiver finds them.
// A name of another of wisp's packages (x.Name, x imported as wisp/<dir>)
// is <dir>.Name, so an opener in one package is found from another.
func readStoreFuncs(fset *token.FileSet, pkg string, files []*ast.File, funcs map[string]*storeFunc) {
	declared := map[string]bool{}
	for _, f := range files {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				declared[fn.Name.Name] = true
			}
		}
	}
	for _, f := range files {
		sqliteName := ""
		wispPkgs := map[string]string{} // by the name the file imports it as: its folder
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			dir, ok := strings.CutPrefix(p, "wisp/")
			if !ok {
				continue
			}
			as := path.Base(p)
			if imp.Name != nil {
				as = imp.Name.Name
			}
			if p == "wisp/lib/gateway/sqlite" {
				sqliteName = as
			}
			wispPkgs[as] = dir
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			sf := &storeFunc{pos: fmt.Sprintf("%s:%d", filepath.ToSlash(fset.Position(fn.Pos()).Filename), fset.Position(fn.Pos()).Line)}
			if fn.Type.Results != nil {
				for _, r := range fn.Type.Results.List {
					if star, ok := r.Type.(*ast.StarExpr); ok {
						if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Store" {
							if x, ok := sel.X.(*ast.Ident); ok && sqliteName != "" && x.Name == sqliteName {
								sf.givesStore = true
							}
						}
					}
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if x, ok := n.X.(*ast.Ident); ok && sqliteName != "" && x.Name == sqliteName {
						if n.Sel.Name == "Open" || n.Sel.Name == "OpenCurrent" {
							sf.opens = true
						}
						return false
					}
					if x, ok := n.X.(*ast.Ident); ok && wispPkgs[x.Name] != "" {
						sf.names = append(sf.names, wispPkgs[x.Name]+"."+n.Sel.Name)
						return false
					}
					if declared[n.Sel.Name] {
						sf.names = append(sf.names, pkg+"."+n.Sel.Name)
					}
				case *ast.Ident:
					if declared[n.Name] {
						sf.names = append(sf.names, pkg+"."+n.Name)
					}
				}
				return true
			})
			name := pkg + "." + fn.Name.Name
			if prev, ok := funcs[name]; ok { // a method and a function, or two methods, of one name
				prev.opens = prev.opens || sf.opens
				prev.givesStore = prev.givesStore || sf.givesStore
				prev.names = append(prev.names, sf.names...)
				continue
			}
			funcs[name] = sf
		}
	}
}
