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

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// diagramTree writes a root rules file and two domains, each with a README.
func diagramTree(t *testing.T) string {
	dir := t.TempDir()
	writeFile(t, dir, rulesFile, "allow:\n  domain-x: [config]\n  domain-y: [config]\n  config: ['-']\n")
	for _, d := range []string{"domain-x", "domain-y"} {
		writeFile(t, dir, "lib/"+d+"/"+rulesFile, "allow:\n  a: [b]\n")
		writeFile(t, dir, "lib/"+d+"/README.md", "# X\n\n```mermaid\n%%dep\ngraph TD\n```\n\ntail\n")
	}
	return dir
}

func TestRunDiagramWritesFiles(t *testing.T) {
	dir := diagramTree(t)
	if err := runDiagram(dir); err != nil {
		t.Fatal(err)
	}
	readme := readFile(t, filepath.Join(dir, "lib/domain-x/README.md"))
	if !strings.Contains(readme, "  a --> b\n") || !strings.HasSuffix(readme, "```\n\ntail\n") {
		t.Errorf("readme:\n%s", readme)
	}
	s := readFile(t, filepath.Join(dir, "DEPENDENCIES.md"))
	if !strings.HasPrefix(s, "# Package dependencies\n") || !strings.Contains(s, "go run ./tools/deplint diagram") ||
		!strings.Contains(s, "```mermaid\n%%dep\n") || !strings.Contains(s, "  domain-x --> config\n") {
		t.Errorf("DEPENDENCIES.md:\n%s", s)
	}
}

func TestRunDiagramIsIdempotent(t *testing.T) {
	dir := diagramTree(t)
	files := []string{"lib/domain-x/README.md", "lib/domain-y/README.md", "DEPENDENCIES.md"}
	if err := runDiagram(dir); err != nil {
		t.Fatal(err)
	}
	first := map[string]string{}
	for _, f := range files {
		first[f] = readFile(t, filepath.Join(dir, f))
	}
	if err := runDiagram(dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if got := readFile(t, filepath.Join(dir, f)); got != first[f] {
			t.Errorf("%s changed on second run:\n%s\nwas:\n%s", f, got, first[f])
		}
	}
}

func TestRunDiagramWritesNothingOnError(t *testing.T) {
	dir := diagramTree(t)
	writeFile(t, dir, "lib/domain-y/README.md", "# no diagram here\n")
	before := readFile(t, filepath.Join(dir, "lib/domain-x/README.md"))
	err := runDiagram(dir)
	if err == nil || !strings.Contains(err.Error(), "lib/domain-y/README.md") ||
		!strings.Contains(err.Error(), "no %%dep diagram block") {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "lib/domain-x/README.md")); got != before {
		t.Errorf("domain-x README was written:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "DEPENDENCIES.md")); err == nil {
		t.Error("DEPENDENCIES.md was written")
	}
}

func TestReplaceDiagramRequiresExactMarker(t *testing.T) {
	readme := "```mermaid\n%%deployment\ngraph TD\n```\n"
	_, err := ReplaceDiagram(readme, "%%dep\n")
	if err == nil || err.Error() != "no %%dep diagram block" {
		t.Errorf("err = %v", err)
	}
}

func TestReplaceDiagramUnterminated(t *testing.T) {
	_, err := ReplaceDiagram("```mermaid\n%%dep\ngraph TD\n", "%%dep\n")
	if err == nil || err.Error() != "unterminated %%dep diagram block" {
		t.Errorf("err = %v", err)
	}
}
