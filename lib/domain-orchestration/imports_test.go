package orchestration_test

import (
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

// The workflows wispd runs read their config through their domains'
// sections, and import nothing of wisp's command, the root config package
// or an app (wisp/apps/...), even through another package. add and remove
// rebuild a stopped session with resume, and remove imports nothing of
// add.
func TestTheWorkflowsWispdRunsImportNoCommandAndNoRootConfig(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{"wisp/command", "wisp/config", "wisp/taskhook", "wisp"}
	for _, c := range []struct {
		name   string
		banned []string
		needs  []string
	}{
		{"add", banned, []string{"wisp/lib/domain-orchestration/resume"}},
		{"remove", append(banned, "wisp/lib/domain-orchestration/add"), []string{"wisp/lib/domain-orchestration/resume"}},
		{"archive", banned, nil},
		{"rename", banned, nil},
	} {
		got := imports(t, root, c.name)
		for _, b := range c.banned {
			if got[b] {
				t.Errorf("%s imports %s", c.name, b)
			}
		}
		for _, p := range slices.Sorted(maps.Keys(got)) {
			if strings.HasPrefix(p, "wisp/apps/") {
				t.Errorf("%s imports %s, an app", c.name, p)
			}
		}
		for _, n := range c.needs {
			if !got[n] {
				t.Errorf("%s doesn't import %s, which rebuilds a stopped task's session", c.name, n)
			}
		}
	}
}
