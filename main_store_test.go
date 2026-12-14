package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// storeCallers are the functions outside wispd that still open the store,
// each with the 7b-5 task that removes it. The list only shrinks: a
// function that opens the store and isn't on it fails
// TestOnlyWispdOpensTheStore, and so does one on it that no longer opens
// the store.
var storeCallers = map[string]string{
	"command.RunResume":           "7b.35",
	"command.resumeAll":           "7b.35",
	"command.RunSetup":            "7b.36",
	"command.rerun":               "7b.36",
	"command.runInWindow":         "7b.36",
	"command.RunPrune":            "7b.37",
	"command.RunSnapshot":         "7b.38",
	"command.RunWatchAgent":       "7b.38",
	"command.RunImport":           "7b.39",
	"command.RunExplain":          "7b.39",
	"command.linkEveryTaskSkills": "7b.39", // install-hooks
}

// storeFunc is a function of wisp's, as TestOnlyWispdOpensTheStore reads
// it: where it is, whether it gives a *sqlite.Store back, and the
// functions of its package it names.
type storeFunc struct {
	pos        string
	givesStore bool
	opens      bool     // it names sqlite.Open or sqlite.OpenCurrent
	names      []string // its package's functions and methods it names, as pkg.Name
}

// Only wispd opens the store (Decision 31), and the commands 7b-5 moves
// to it. It reads every non-test file outside apps/wispd, the sqlite
// gateway and tools, test builds' files included. An opener is a function
// that names sqlite.Open or sqlite.OpenCurrent, or another opener, and
// gives a *sqlite.Store back, as openStore and quietStore do; a caller is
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
			case path == "apps/wispd", path == "lib/gateway/sqlite", path == "tools", path == "prototype",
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

	openers := map[string]bool{}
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
	callers := map[string]bool{}
	for name, f := range funcs {
		if !openers[name] && (f.opens || slices.ContainsFunc(f.names, func(n string) bool { return openers[n] })) {
			callers[name] = true
		}
	}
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
	if len(openers) == 0 {
		t.Error("found no function that opens the store: the test no longer reads wisp's source")
	}
}

// readStoreFuncs adds the functions and methods of one package's files
// to funcs, keyed pkg.Name, pkg being its folder (main for wisp's own):
// methods by their name alone, so a call through any receiver finds them.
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
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == "wisp/lib/gateway/sqlite" {
				sqliteName = "sqlite"
				if imp.Name != nil {
					sqliteName = imp.Name.Name
				}
			}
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
