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
		{"wisp/lib/gateway/tmux/sub", "gateway/tmux", ""},
		{"wisp/lib/common/x/y", "common/x", ""},
		{"wisp/tools/deplint", "tools/deplint", ""},
		{"wisp/lib/domain-task/members", "domain-task", "members"},
		{"wisp/lib/domain-task", "domain-task", ""},
		{"wisp/lib/domain-platform-events/log", "domain-platform-events", "log"},
		{"wisp/lib/wire", "wire", ""},
		{"wisp/lib/client/sub", "client", ""},
		{"wisp/lib", "lib", ""},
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
	vs := Lint(root, nil, []Package{pkg("wisp/a", "wisp/lib/gateway/tmux"), pkg("wisp/lib/gateway/tmux")})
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
		pkg("wisp/lib/gateway/tmux", "wisp/lib/common/log", "wisp/command"),
		pkg("wisp/lib/gateway/git", "wisp/lib/common/log", "wisp/command"),
		pkg("wisp/lib/common/log"),
		pkg("wisp/command"),
		pkg("wisp/lib/domain-task/x", "wisp/lib/domain-platform-events/log"),
		pkg("wisp/lib/domain-platform-events/log"),
	}
	domains := map[string]Rules{"domain-task": {}, "domain-platform-events": {}}
	vs := Lint(root, domains, pkgs)
	// tmux gets the union of both keys; git only gets common/*.
	if len(vs) != 1 || vs[0].From != "wisp/lib/gateway/git" || vs[0].To != "wisp/command" {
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
		pkg("wisp/scripts/sub", "wisp/scripts/x"),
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
		pkg("wisp/lib/domain-task/service", "wisp/lib/domain-task/members", "wisp/lib/domain-task/store"),
		pkg("wisp/lib/domain-task/members"),
		pkg("wisp/lib/domain-task/store"),
	}
	vs := Lint(root, domains, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/lib/domain-task/service" || vs[0].To != "wisp/lib/domain-task/store" ||
		vs[0].Reason != "not allowed by lib/domain-task/.deplint.rules.yml" {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainSameFolderAllowed(t *testing.T) {
	root := allow(map[string][]string{"domain-task": {"-"}})
	domains := map[string]Rules{"domain-task": allow(map[string][]string{"service": {"-"}})}
	pkgs := []Package{pkg("wisp/lib/domain-task/service", "wisp/lib/domain-task/service/inner"), pkg("wisp/lib/domain-task/service/inner")}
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
	vs := Lint(root, nil, []Package{pkg("wisp/lib/gateway/t"), pkg("wisp/lib/common/l")})
	if len(vs) != 1 || !strings.Contains(vs[0].Reason, "rules cycle: common/l -> gateway/t -> common/l") {
		t.Fatalf("got %+v", vs)
	}
}

func TestDomainRulesCycle(t *testing.T) {
	root := allow(map[string][]string{"domain-task": {"-"}})
	domains := map[string]Rules{"domain-task": allow(map[string][]string{"x": {"y"}, "y": {"x"}})}
	vs := Lint(root, domains, []Package{pkg("wisp/lib/domain-task/x"), pkg("wisp/lib/domain-task/y")})
	if len(vs) != 1 || vs[0].From != "lib/domain-task/.deplint.rules.yml" || !strings.Contains(vs[0].Reason, "x -> y -> x") {
		t.Fatalf("got %+v", vs)
	}
}

func TestGatewaysNeverImportEachOther(t *testing.T) {
	root := allow(map[string][]string{"gateway/a": {"gateway/b"}, "gateway/b": {"-"}})
	vs := Lint(root, nil, []Package{pkg("wisp/lib/gateway/a", "wisp/lib/gateway/b"), pkg("wisp/lib/gateway/b")})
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
		pkg("wisp/apps/cli", "wisp/lib/domain-task/x"),
		pkg("wisp/apps/wispd", "wisp/lib/domain-task/x"),
		pkg("wisp/lib/domain-task/x"),
	}
	vs := Lint(root, map[string]Rules{"domain-task": {}}, pkgs)
	if len(vs) != 1 || vs[0].From != "wisp/apps/cli" || vs[0].Reason != "only wispd imports domains" {
		t.Fatalf("got %+v", vs)
	}
}

// An app's local check of a command refused to agents may import exactly
// two domain packages, when its rules list their units: who is calling,
// and the policy's check. Any other package of those domains is still
// wispd's.
func TestAppsImportOnlyTheTwoLocalCheckPackages(t *testing.T) {
	root := allow(map[string][]string{
		"apps/cli":               {"domain-agent", "domain-platform-policy"},
		"apps/picker":            {"-"},
		"domain-agent":           {"-"},
		"domain-platform-policy": {"-"},
	})
	domains := map[string]Rules{"domain-agent": {}, "domain-platform-policy": {}}
	const (
		callerPath = "wisp/lib/domain-agent/caller"
		checkPath  = "wisp/lib/domain-platform-policy/check"
		agentPath  = "wisp/lib/domain-agent/agent"
	)
	for name, c := range map[string]struct {
		p    Package
		want []Violation
	}{
		"caller":                      {pkg("wisp/apps/cli", callerPath), nil},
		"check":                       {pkg("wisp/apps/cli", checkPath), nil},
		"caller, from a test":         {Package{ImportPath: "wisp/apps/cli", XTestImports: []string{callerPath}}, nil},
		"another package of a domain": {pkg("wisp/apps/cli", agentPath), []Violation{{"wisp/apps/cli", agentPath, "only wispd imports domains"}}},
		"caller, rules without it":    {pkg("wisp/apps/picker", callerPath), []Violation{{"wisp/apps/picker", callerPath, "not allowed by .deplint.rules.yml"}}},
	} {
		pkgs := []Package{c.p, pkg(callerPath), pkg(checkPath), pkg(agentPath)}
		if vs := Lint(root, domains, pkgs); !slices.Equal(vs, c.want) {
			t.Errorf("%s: got %+v, want %+v", name, vs, c.want)
		}
	}
}

// Only the root main package imports an app, even when the rules allow it:
// everything else reaches wispd through client.
func TestNothingImportsAnApp(t *testing.T) {
	root := allow(map[string][]string{
		"main":       {"apps/wispd", "command"},
		"command":    {"apps/*", "client"},
		"apps/cli":   {"apps/wispd"},
		"apps/wispd": {"-"},
		"client":     {"-"},
	})
	pkgs := []Package{
		pkg("wisp", "wisp/apps/wispd"),
		pkg("wisp/command", "wisp/apps/wispd", "wisp/apps/wispd/internal/server", "wisp/lib/client"),
		pkg("wisp/apps/cli", "wisp/apps/wispd"),
		pkg("wisp/apps/wispd", "wisp/apps/wispd/internal/server"),
		pkg("wisp/apps/wispd/internal/server"),
		pkg("wisp/lib/client"),
	}
	vs := Lint(root, nil, pkgs)
	const reason = "apps are never imported; reach wispd through client"
	want := []Violation{
		{"wisp/apps/cli", "wisp/apps/wispd", reason},
		{"wisp/command", "wisp/apps/wispd", reason},
		{"wisp/command", "wisp/apps/wispd/internal/server", reason},
	}
	if !slices.Equal(vs, want) {
		t.Fatalf("got %+v\nwant %+v", vs, want)
	}
}

func TestExecOnlyInAllowedUnits(t *testing.T) {
	root := Rules{
		Allow: map[string][]string{"a": {"-"}, "gateway/tmux": {"-"}},
		Exec:  []string{"gateway/*"},
	}
	pkgs := []Package{pkg("wisp/a", "os/exec"), pkg("wisp/lib/gateway/tmux", "os/exec")}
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
		if p.ImportPath == "wisp/lib/gateway/process" {
			if !slices.Contains(p.Imports, "os/exec") {
				t.Fatalf("wisp/lib/gateway/process imports %v, want os/exec", p.Imports)
			}
			return
		}
	}
	t.Fatal("wisp/lib/gateway/process not found")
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
		pkg("wisp/lib/domain-x/a", "wisp/lib/domain-x/b"),
		pkg("wisp/lib/domain-x/b", "wisp/lib/domain-x/a"),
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
		if !strings.HasPrefix(p.ImportPath, "wisp/lib/domain-") || !strings.HasSuffix(p.ImportPath, "/config") ||
			strings.HasPrefix(p.ImportPath, "wisp/lib/domain-platform-config/") {
			continue
		}
		found++
		for _, imp := range p.Imports {
			if !strings.HasPrefix(imp, "wisp/") {
				continue
			}
			if !strings.HasPrefix(imp, "wisp/lib/domain-platform-config/") && !strings.HasPrefix(imp, "wisp/lib/common/") {
				t.Errorf("%s imports %s, want only wisp/lib/domain-platform-config/... and wisp/lib/common/...", p.ImportPath, imp)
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

// testkit runs wisp, tmux and git for tests: only test files import it,
// even where the rules allow it, so it never reaches the binary.
func TestTestkitIsOnlyImportedByTests(t *testing.T) {
	root := allow(map[string][]string{"a": {"testkit"}, "testkit": {"-"}})
	for name, c := range map[string]struct {
		p    Package
		want []Violation
	}{
		"non-test import": {pkg("wisp/a", "wisp/lib/testkit"), []Violation{{"wisp/a", "wisp/lib/testkit", "testkit is for tests"}}},
		"in-package test": {Package{ImportPath: "wisp/a", TestImports: []string{"wisp/lib/testkit"}}, nil},
		"external test":   {Package{ImportPath: "wisp/a", XTestImports: []string{"wisp/lib/testkit"}}, nil},
	} {
		if vs := Lint(root, nil, []Package{c.p, pkg("wisp/lib/testkit")}); !slices.Equal(vs, c.want) {
			t.Errorf("%s: got %+v, want %+v", name, vs, c.want)
		}
	}
}

// addtest records adds for the workflows' tests: only test files import
// it, even where a domain's rules allow it.
func TestAddtestIsOnlyImportedByTests(t *testing.T) {
	const addtest = "wisp/lib/domain-orchestration/addtest"
	root := allow(map[string][]string{"domain-orchestration": {"-"}})
	domains := map[string]Rules{"domain-orchestration": allow(map[string][]string{"remove": {"addtest"}, "addtest": {"-"}})}
	for name, c := range map[string]struct {
		p    Package
		want []Violation
	}{
		"non-test import": {pkg("wisp/lib/domain-orchestration/remove", addtest),
			[]Violation{{"wisp/lib/domain-orchestration/remove", addtest, "addtest is for tests"}}},
		"in-package test": {Package{ImportPath: "wisp/lib/domain-orchestration/remove", TestImports: []string{addtest}}, nil},
		"external test":   {Package{ImportPath: "wisp/lib/domain-orchestration/remove", XTestImports: []string{addtest}}, nil},
	} {
		if vs := Lint(root, domains, []Package{c.p, pkg(addtest)}); !slices.Equal(vs, c.want) {
			t.Errorf("%s: got %+v, want %+v", name, vs, c.want)
		}
	}
}
