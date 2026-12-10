package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagramSortsEdges(t *testing.T) {
	r := Rules{Allow: map[string][]string{
		"b":         {"z", "a"},
		"a":         {"config", "allocation-codes"},
		"gateway/*": {"config"},
	}}
	want := "%%dep\ngraph TD\n  subgraph \" \"\n" +
		"  a --> allocation-codes\n  a --> config\n  b --> a\n  b --> z\n  gateway/* --> config\n" +
		"  end\n"
	if got := Diagram(r); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDiagramDashIsBareNode(t *testing.T) {
	r := Rules{Allow: map[string][]string{"config": {"-"}, "a": {"config"}}}
	want := "%%dep\ngraph TD\n  subgraph \" \"\n  a --> config\n  config\n  end\n"
	if got := Diagram(r); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReplaceDiagramKeepsTheRest(t *testing.T) {
	before := "# Title\n\ntext\n\n## Dependency diagram\n\n"
	after := "\n## Other\n\nmore\n"
	old := "```mermaid\n%%dep\ngraph TD\n  subgraph \" \"\n  end\n```\n"
	readme := before + old + after
	diagram := "%%dep\ngraph TD\n  subgraph \" \"\n  a --> b\n  end\n"
	got, err := ReplaceDiagram(readme, diagram)
	if err != nil {
		t.Fatal(err)
	}
	want := before + "```mermaid\n" + diagram + "```\n" + after
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReplaceDiagramMissingBlock(t *testing.T) {
	for _, readme := range []string{"# no block\n", "```mermaid\ngraph TD\n  a --> b\n```\n"} {
		_, err := ReplaceDiagram(readme, "%%dep\n")
		if err == nil || err.Error() != "no %%dep diagram block" {
			t.Errorf("readme %q: err = %v", readme, err)
		}
	}
}

func TestDiagramIsStable(t *testing.T) {
	r := Rules{Allow: map[string][]string{"a": {"c", "b"}, "b": {"-"}, "c": {"b"}, "d": {"a"}}}
	if a, b := Diagram(r), Diagram(r); a != b {
		t.Errorf("differs:\n%s\n%s", a, b)
	}
}

func TestRunDiagramWritesFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(rulesFile, "allow:\n  domain-x: [config]\n  config: ['-']\n")
	write("domain-x/"+rulesFile, "allow:\n  a: [b]\n")
	write("domain-x/README.md", "# X\n\n```mermaid\n%%dep\ngraph TD\n```\n\ntail\n")
	if err := runDiagram(dir); err != nil {
		t.Fatal(err)
	}
	readme, _ := os.ReadFile(filepath.Join(dir, "domain-x/README.md"))
	if !strings.Contains(string(readme), "  a --> b\n") || !strings.HasSuffix(string(readme), "```\n\ntail\n") {
		t.Errorf("readme:\n%s", readme)
	}
	deps, _ := os.ReadFile(filepath.Join(dir, "DEPENDENCIES.md"))
	s := string(deps)
	if !strings.HasPrefix(s, "# Package dependencies\n") || !strings.Contains(s, "go run ./tools/deplint diagram") ||
		!strings.Contains(s, "```mermaid\n%%dep\n") || !strings.Contains(s, "  domain-x --> config\n") {
		t.Errorf("DEPENDENCIES.md:\n%s", s)
	}
}
