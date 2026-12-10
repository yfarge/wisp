package main

import (
	"slices"
	"strings"
	"testing"
)

func pkg(path string, imports ...string) Package {
	return Package{ImportPath: path, Imports: imports}
}

func allow(m map[string][]string) Rules { return Rules{Allow: m} }

// reasons returns the Reason text of every violation, for simple assertions.
func reasons(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Reason)
	}
	return out
}

func TestUnitOf(t *testing.T) {
	cases := []struct {
		in, unit, folder string
	}{
		{"wisp", "main", ""},
		{"wisp/command", "command", ""},
		{"wisp/apps/cli", "apps/cli", ""},
		{"wisp/gateway/tmux/sub", "gateway/tmux", ""},
		{"wisp/common/x/y", "common/x", ""},
		{"wisp/tools/deplint", "tools/deplint", ""},
		{"wisp/domain-task/members", "domain-task", "members"},
		{"wisp/domain-task", "domain-task", ""},
		{"wisp/domain-platform-events/log", "domain-platform-events", "log"},
	}
	for _, c := range cases {
		unit, folder := UnitOf(c.in)
		if unit != c.unit || folder != c.folder {
			t.Errorf("UnitOf(%q) = (%q, %q), want (%q, %q)", c.in, unit, folder, c.unit, c.folder)
		}
	}
}

func TestUnknownUnit(t *testing.T) {
	root := allow(map[string][]string{"a": {"-"}})
	vs := Lint(root, nil, []Package{pkg("wisp/a"), pkg("wisp/b")})
	if len(vs) != 1 || vs[0].From != "b" || vs[0].Reason != "no rules for this unit" {
		t.Fatalf("got %+v", vs)
	}
}

func TestImportNotAllowed(t *testing.T) {
	root := allow(map[string][]string{"a": {"c"}, "b": {"-"}, "c": {"-"}})
	pkgs := []Package{pkg("wisp/a", "wisp/b", "wisp/c", "fmt"), pkg("wisp/b"), pkg("wisp/c")}
	vs := Lint(root, nil, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/a" || vs[0].To != "wisp/b" ||
		vs[0].Reason != "not allowed by .deplint.rules.yml" {
		t.Fatalf("got %+v", vs)
	}
}

func TestGlobAllows(t *testing.T) {
	root := allow(map[string][]string{"a": {"gateway/*"}, "gateway/tmux": {"-"}})
	vs := Lint(root, nil, []Package{pkg("wisp/a", "wisp/gateway/tmux"), pkg("wisp/gateway/tmux")})
	if len(vs) != 0 {
		t.Fatalf("got %+v", vs)
	}
}

func TestGlobKeys(t *testing.T) {
	root := allow(map[string][]string{
		"gateway/*":         {"common/*"},
		"gateway/tmux":      {"command"},
		"common/*":          {"-"},
		"command":           {"-"},
		"domain-task":       {"domain-platform-*"},
		"domain-platform-*": {"-"},
	})
	pkgs := []Package{
		pkg("wisp/gateway/tmux", "wisp/common/log", "wisp/command"),
		pkg("wisp/gateway/git", "wisp/common/log", "wisp/command"),
		pkg("wisp/common/log"),
		pkg("wisp/command"),
		pkg("wisp/domain-task/x", "wisp/domain-platform-events/log"),
		pkg("wisp/domain-platform-events/log"),
	}
	domains := map[string]Rules{"domain-task": {}, "domain-platform-events": {}}
	vs := Lint(root, domains, pkgs)
	// tmux gets the union of both keys; git only gets common/*.
	if len(vs) != 1 || vs[0].From != "wisp/gateway/git" || vs[0].To != "wisp/command" {
		t.Fatalf("got %+v", vs)
	}
}

func TestDashNoneAllowsNothing(t *testing.T) {
	root := allow(map[string][]string{"a": {"-"}, "b": {"-"}})
	vs := Lint(root, nil, []Package{pkg("wisp/a", "wisp/b"), pkg("wisp/b")})
	if len(vs) != 1 || vs[0].Reason != "not allowed by .deplint.rules.yml" {
		t.Fatalf("got %+v", vs)
	}
}

func TestSameUnitAlwaysAllowed(t *testing.T) {
	root := allow(map[string][]string{"scripts": {"-"}, "apps/cli": {"-"}})
	pkgs := []Package{
		pkg("wisp/scripts/setup", "wisp/scripts/x"),
		pkg("wisp/scripts/x"),
		pkg("wisp/apps/cli/sub", "wisp/apps/cli"),
		pkg("wisp/apps/cli"),
	}
	if vs := Lint(root, nil, pkgs); len(vs) != 0 {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainFolderRule(t *testing.T) {
	root := allow(map[string][]string{"domain-task": {"-"}})
	domains := map[string]Rules{"domain-task": allow(map[string][]string{
		"service": {"members"},
		"members": {"-"},
		"store":   {"-"},
	})}
	pkgs := []Package{
		pkg("wisp/domain-task/service", "wisp/domain-task/members", "wisp/domain-task/store"),
		pkg("wisp/domain-task/members"),
		pkg("wisp/domain-task/store"),
	}
	vs := Lint(root, domains, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/domain-task/service" || vs[0].To != "wisp/domain-task/store" ||
		vs[0].Reason != "not allowed by domain-task/.deplint.rules.yml" {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainSameFolderAllowed(t *testing.T) {
	root := allow(map[string][]string{"domain-task": {"-"}})
	domains := map[string]Rules{"domain-task": allow(map[string][]string{"service": {"-"}})}
	pkgs := []Package{pkg("wisp/domain-task/service", "wisp/domain-task/service/inner"), pkg("wisp/domain-task/service/inner")}
	if vs := Lint(root, domains, pkgs); len(vs) != 0 {
		t.Fatalf("got %+v", vs)
	}
}

func TestRulesCycle(t *testing.T) {
	root := allow(map[string][]string{"a": {"b"}, "b": {"a"}})
	vs := Lint(root, nil, []Package{pkg("wisp/a"), pkg("wisp/b")})
	if len(vs) != 1 || !strings.Contains(vs[0].Reason, "a -> b -> a") {
		t.Fatalf("got %+v", vs)
	}
}

func TestRulesCycleThroughGlobs(t *testing.T) {
	root := allow(map[string][]string{"gateway/*": {"common/*"}, "common/*": {"gateway/*"}})
	vs := Lint(root, nil, []Package{pkg("wisp/gateway/t"), pkg("wisp/common/l")})
	if len(vs) != 1 || !strings.Contains(vs[0].Reason, "rules cycle: common/l -> gateway/t -> common/l") {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainRulesCycle(t *testing.T) {
	root := allow(map[string][]string{"domain-task": {"-"}})
	domains := map[string]Rules{"domain-task": allow(map[string][]string{"x": {"y"}, "y": {"x"}})}
	vs := Lint(root, domains, []Package{pkg("wisp/domain-task/x"), pkg("wisp/domain-task/y")})
	if len(vs) != 1 || !strings.Contains(vs[0].Reason, "x -> y -> x") {
		t.Fatalf("got %+v", vs)
	}
}

func TestGatewaysNeverImportEachOther(t *testing.T) {
	root := allow(map[string][]string{"gateway/a": {"gateway/b"}, "gateway/b": {"-"}})
	vs := Lint(root, nil, []Package{pkg("wisp/gateway/a", "wisp/gateway/b"), pkg("wisp/gateway/b")})
	if !slices.Equal(reasons(vs), []string{"gateways never import each other"}) {
		t.Fatalf("got %+v", vs)
	}
}

func TestOnlyWispdImportsDomains(t *testing.T) {
	root := allow(map[string][]string{
		"apps/cli":    {"domain-*"},
		"apps/wispd":  {"domain-*"},
		"domain-task": {"-"},
	})
	pkgs := []Package{
		pkg("wisp/apps/cli", "wisp/domain-task/x"),
		pkg("wisp/apps/wispd", "wisp/domain-task/x"),
		pkg("wisp/domain-task/x"),
	}
	vs := Lint(root, map[string]Rules{"domain-task": {}}, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/apps/cli" || vs[0].Reason != "only wispd imports domains" {
		t.Fatalf("got %+v", vs)
	}
}

func TestExecOnlyInAllowedUnits(t *testing.T) {
	root := Rules{
		Allow: map[string][]string{"a": {"-"}, "gateway/tmux": {"-"}},
		Exec:  []string{"gateway/*"},
	}
	pkgs := []Package{pkg("wisp/a", "os/exec"), pkg("wisp/gateway/tmux", "os/exec")}
	vs := Lint(root, nil, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/a" || vs[0].To != "os/exec" || vs[0].Reason != "only gateways run commands" {
		t.Fatalf("got %+v", vs)
	}
}

func TestViolationsSorted(t *testing.T) {
	root := allow(map[string][]string{"a": {"-"}, "b": {"-"}, "c": {"-"}})
	pkgs := []Package{pkg("wisp/b", "wisp/c", "wisp/a"), pkg("wisp/a"), pkg("wisp/c")}
	vs := Lint(root, nil, pkgs)
	if len(vs) != 2 || vs[0].To != "wisp/a" || vs[1].To != "wisp/c" {
		t.Fatalf("got %+v", vs)
	}
}

func TestLoadPackagesSeesDarwin(t *testing.T) {
	if !slices.Contains(listEnv, "GOOS=darwin") {
		t.Fatalf("listEnv = %v, want GOOS=darwin", listEnv)
	}
	t.Chdir("../..") // the repo root
	pkgs, err := loadPackages()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		if p.ImportPath == "wisp/gateway/process" {
			if !slices.Contains(p.Imports, "os/exec") {
				t.Fatalf("wisp/gateway/process imports %v, want os/exec", p.Imports)
			}
			return
		}
	}
	t.Fatal("wisp/gateway/process not found")
}

func TestUnknownUnitReportedOnce(t *testing.T) {
	root := allow(map[string][]string{"a": {"-"}})
	pkgs := []Package{pkg("wisp/b", "wisp/a", "wisp/c"), pkg("wisp/a")}
	vs := Lint(root, nil, pkgs)
	if len(vs) != 1 || vs[0].From != "b" || vs[0].Reason != "no rules for this unit" {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainWithoutRulesFile(t *testing.T) {
	root := allow(map[string][]string{"domain-x": {"-"}})
	pkgs := []Package{
		pkg("wisp/domain-x/a", "wisp/domain-x/b"),
		pkg("wisp/domain-x/b", "wisp/domain-x/a"),
	}
	vs := Lint(root, nil, pkgs)
	if len(vs) != 1 || vs[0].From != "domain-x" || vs[0].To != "" || vs[0].Reason != "no rules file" {
		t.Fatalf("got %+v", vs)
	}
}

// deplint's rules can't say that a domain's config folder reaches only the
// platform config and common code, so this checks it.
func TestDomainConfigImportsOnlyPlatformConfigAndCommon(t *testing.T) {
	t.Chdir("../..") // the repo root
	pkgs, err := loadPackages()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, p := range pkgs {
		if !strings.HasPrefix(p.ImportPath, "wisp/domain-") || !strings.HasSuffix(p.ImportPath, "/config") ||
			strings.HasPrefix(p.ImportPath, "wisp/domain-platform-config/") {
			continue
		}
		found++
		for _, imp := range p.Imports {
			if !strings.HasPrefix(imp, "wisp/") {
				continue
			}
			if !strings.HasPrefix(imp, "wisp/domain-platform-config/") && !strings.HasPrefix(imp, "wisp/common/") {
				t.Errorf("%s imports %s, want only wisp/domain-platform-config/... and wisp/common/...", p.ImportPath, imp)
			}
		}
	}
	if found == 0 {
		t.Fatal("no domain config packages found")
	}
}

func TestTestImportsAreLintedLikeImports(t *testing.T) {
	root := allow(map[string][]string{"a": {"-"}, "b": {"-"}})
	for name, p := range map[string]Package{
		"in-package test": {ImportPath: "wisp/a", TestImports: []string{"wisp/b"}},
		"external test":   {ImportPath: "wisp/a", XTestImports: []string{"wisp/b"}},
	} {
		vs := Lint(root, nil, []Package{p, pkg("wisp/b")})
		if len(vs) != 1 || vs[0].From != "wisp/a" || vs[0].To != "wisp/b" || vs[0].Reason != "not allowed by .deplint.rules.yml" {
			t.Errorf("%s: got %+v", name, vs)
		}
	}
}
