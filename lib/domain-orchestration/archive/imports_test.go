package archive

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// imports are the wisp packages the package at dir imports, directly or
// through others, its tests left out: by import path.
func imports(t *testing.T, root, dir string) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range f.Imports {
				path, _ := strconv.Unquote(spec.Path.Value)
				rel, ok := strings.CutPrefix(path, "wisp/")
				if path == "wisp" {
					rel, ok = ".", true
				}
				if !ok || seen[path] {
					continue
				}
				seen[path] = true
				walk(filepath.Join(root, rel))
			}
		}
	}
	walk(dir)
	return seen
}

// archive runs in wispd: it reads its config through its domains'
// sections, and imports nothing of wisp's command or the root config
// package, even through another package.
func TestArchiveImportsNoCommandAndNoRootConfig(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	got := imports(t, root, ".")
	for _, banned := range []string{"wisp/command", "wisp/config", "wisp/taskhook", "wisp"} {
		if got[banned] {
			t.Errorf("archive imports %s", banned)
		}
	}
}
