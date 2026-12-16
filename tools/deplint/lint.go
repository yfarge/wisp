package main

import (
	"slices"
	"sort"
	"strings"
)

const modulePrefix = "wisp/"

// testkitUnit is the tests' kit: the sandbox and the test wispd. Only test
// files import it, so it never reaches the binary.
const testkitUnit = "testkit"

// addtestPath is the workflows' tests' way to record an add. Only test
// files import it, though the domain's rules let its workflows do.
const addtestPath = "wisp/lib/domain-orchestration/addtest"

// localChecks are the two domain packages an app other than wispd may
// import, when its rules allow their units: who is calling, and the
// policy's check. They let a command refused to agents check its caller
// before it reaches wispd, since db restore, daemon install and
// install-hooks run while wispd is down. Neither opens the store.
var localChecks = []string{"wisp/lib/domain-agent/caller", "wisp/lib/domain-platform-policy/check"}

// forTestsOnly returns the name of what imp is when only test files may
// import it ("testkit", "addtest"), or "".
func forTestsOnly(imp string) string {
	if unit, _ := UnitOf(imp); isWisp(imp) && unit == testkitUnit {
		return testkitUnit
	}
	if imp == addtestPath {
		return "addtest"
	}
	return ""
}

// Violation is one broken rule. From and To are import paths or unit names.
type Violation struct {
	From, To, Reason string
}

// UnitOf returns the unit an import path belongs to. For packages inside a
// domain-* unit it also returns the folder below the unit. Shared packages
// live under lib/, and their unit names leave it out: wisp/lib/gateway/git
// is in unit gateway/git.
func UnitOf(importPath string) (unit, folder string) {
	if importPath == "wisp" {
		return "main", ""
	}
	segs := strings.Split(strings.TrimPrefix(importPath, modulePrefix), "/")
	if segs[0] == libDir && len(segs) > 1 {
		segs = segs[1:]
	}
	switch segs[0] {
	case "apps", "gateway", "common", "tools":
		if len(segs) > 1 {
			return segs[0] + "/" + segs[1], ""
		}
	}
	if strings.HasPrefix(segs[0], "domain-") && len(segs) > 1 {
		return segs[0], segs[1]
	}
	return segs[0], ""
}

func isWisp(importPath string) bool {
	return importPath == "wisp" || strings.HasPrefix(importPath, modulePrefix)
}

// allImports is the package's imports, its tests' too, each once.
func (p Package) allImports() []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
		for _, imp := range list {
			if !seen[imp] {
				seen[imp] = true
				out = append(out, imp)
			}
		}
	}
	return out
}

// Lint checks pkgs (their test imports too) against the root rules and the per-domain rules, keyed by
// domain unit name (for example "domain-task"). A package's own imports
// (not its tests') must not name testkit, whatever the rules allow.
func Lint(root Rules, domains map[string]Rules, pkgs []Package) []Violation {
	var vs []Violation
	units := map[string]bool{}
	folders := map[string]map[string]bool{} // domain unit -> folders
	for _, p := range pkgs {
		unit, folder := UnitOf(p.ImportPath)
		units[unit] = true
		if folder != "" {
			if folders[unit] == nil {
				folders[unit] = map[string]bool{}
			}
			folders[unit][folder] = true
		}
	}

	reported := map[string]bool{}
	for _, p := range pkgs {
		unit, folder := UnitOf(p.ImportPath)
		_, found := root.allowedFor(unit)
		if !found && !reported[unit] {
			reported[unit] = true
			vs = append(vs, Violation{From: unit, Reason: "no rules for this unit"})
		}
		_, hasRulesFile := domains[unit]
		missingFile := strings.HasPrefix(unit, "domain-") && !hasRulesFile
		if missingFile && !reported["file:"+unit] {
			reported["file:"+unit] = true
			vs = append(vs, Violation{From: unit, Reason: "no rules file"})
		}
		for _, imp := range p.Imports {
			if name := forTestsOnly(imp); name != "" && name != forTestsOnly(p.ImportPath) {
				vs = append(vs, Violation{p.ImportPath, imp, name + " is for tests"})
			}
		}
		for _, imp := range p.allImports() {
			if imp == "os/exec" && !anyMatch(root.Exec, unit) {
				vs = append(vs, Violation{p.ImportPath, imp, "only gateways run commands"})
			}
			if !isWisp(imp) || !found || missingFile {
				continue
			}
			if reason := importProblem(root, domains, unit, folder, imp); reason != "" {
				vs = append(vs, Violation{p.ImportPath, imp, reason})
			}
		}
	}

	vs = append(vs, cycleViolations(root, sortedKeys(units), rulesFile)...)
	for _, d := range sortedKeys(domains) {
		vs = append(vs, cycleViolations(domains[d], sortedKeys(folders[d]), domainRulesFile(d))...)
	}

	sort.SliceStable(vs, func(i, j int) bool {
		if vs[i].From != vs[j].From {
			return vs[i].From < vs[j].From
		}
		return vs[i].To < vs[j].To
	})
	return vs
}

// importProblem returns why an import from unit (and domain folder) to imp is
// not allowed, or "" if it is.
func importProblem(root Rules, domains map[string]Rules, unit, folder, imp string) string {
	toUnit, toFolder := UnitOf(imp)
	if strings.HasPrefix(unit, "gateway/") && strings.HasPrefix(toUnit, "gateway/") && unit != toUnit {
		return "gateways never import each other"
	}
	if strings.HasPrefix(unit, "apps/") && unit != "apps/wispd" && strings.HasPrefix(toUnit, "domain-") && !slices.Contains(localChecks, imp) {
		return "only wispd imports domains"
	}
	// The root main package is the binary's composition root: it routes
	// _daemon to wispd.Run. Everything else reaches the daemon through client.
	if strings.HasPrefix(toUnit, "apps/") && unit != toUnit && unit != "main" {
		return "apps are never imported; reach wispd through client"
	}
	if unit == toUnit {
		if !strings.HasPrefix(unit, "domain-") || folder == toFolder {
			return ""
		}
		if domains[unit].allows(folder, toFolder) {
			return ""
		}
		return "not allowed by " + domainRulesFile(unit)
	}
	if root.allows(unit, toUnit) {
		return ""
	}
	return "not allowed by " + rulesFile
}

func anyMatch(patterns []string, name string) bool {
	for _, p := range patterns {
		if matches(p, name) {
			return true
		}
	}
	return false
}

// cycleViolations expands the rules over the names that exist and reports the
// first cycle found by a depth-first search, in sorted name order.
func cycleViolations(r Rules, names []string, file string) []Violation {
	edges := map[string][]string{}
	for _, from := range names {
		list, _ := r.allowedFor(from)
		for _, entry := range list {
			if entry == "-" {
				continue
			}
			for _, to := range names {
				if to != from && matches(entry, to) {
					edges[from] = append(edges[from], to)
				}
			}
		}
		sort.Strings(edges[from])
	}

	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var stack []string
	var cycle []string
	var visit func(n string) bool
	visit = func(n string) bool {
		state[n] = visiting
		stack = append(stack, n)
		for _, m := range edges[n] {
			if state[m] == visiting {
				start := len(stack) - 1
				for stack[start] != m {
					start--
				}
				cycle = append(append([]string{}, stack[start:]...), m)
				return true
			}
			if state[m] == 0 && visit(m) {
				return true
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = done
		return false
	}
	for _, n := range names {
		if state[n] == 0 && visit(n) {
			return []Violation{{From: file, To: cycle[0], Reason: "rules cycle: " + strings.Join(cycle, " -> ")}}
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
