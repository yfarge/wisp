package api_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wisp/apps/wispd"
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// texts are the lines' texts, each with its stream: "out: …" or "err: …".
func texts(lines []wire.Line) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.Stream+": "+l.Text)
	}
	return out
}

// POST /v1/import is wisp import: a dry run says what it would import
// from the old JSON records and changes nothing; then it imports them and
// moves their folder aside; then there is nothing to import. An agent is
// refused, as wisp import refuses it.
func TestImportPreviewsThenImportsTheOldRecords(t *testing.T) {
	var records string
	d := fixtureWith(t, func(o *wispd.Options) {
		records = filepath.Join(o.Home, "records")
		o.LegacyDir = records
	})
	// After wispd started, which imports what it finds there as it starts.
	if err := os.MkdirAll(records, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(d.home, "old", "backend", "a")
	record := `{"name":"a","repo":"github.com/acme/backend","repo_name":"backend","worktree_path":"` + gone + `","created_at":"2026-07-20T19:39:50Z"}`
	if err := os.WriteFile(filepath.Join(records, "a.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := d.said(wire.PathImport, map[string]string{"AI_AGENT": "claude-code"}, wire.Import{}); !isCode(err, errs.RefusedForAgent) {
		t.Errorf("an agent's import: %v, want refused_for_agent", err)
	}

	lines, err := d.said(wire.PathImport, nil, wire.Import{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"out: wisp: would import 1 records from " + records + " into " + d.paths.DB,
		"out:   worktree missing (flagged; wisp prune will offer to remove them) (1):",
		"out:     backend/a",
		"out: wisp: then " + records + " would move to " + records + ".bak",
	}
	if got := texts(lines); !slices.Equal(got, want) {
		t.Errorf("the dry run said %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(records, "a.json")); err != nil {
		t.Errorf("the dry run moved the records: %v", err)
	}

	lines, err = d.said(wire.PathImport, nil, wire.Import{})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{
		"out: wisp: imported 1 records from " + records + " into " + d.paths.DB,
		"out:   worktree missing (flagged; wisp prune will offer to remove them) (1):",
		"out:     backend/a",
		"out: wisp: the JSON records are kept in " + records + ".bak",
	}
	if got := texts(lines); !slices.Equal(got, want) {
		t.Errorf("the import said %q, want %q", got, want)
	}
	if d.taskOf(t, "backend/a") == nil {
		t.Error("backend/a wasn't imported")
	}

	lines, err = d.said(wire.PathImport, nil, wire.Import{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := texts(lines), []string{"out: wisp: no JSON records in " + records + "; nothing to import"}; !slices.Equal(got, want) {
		t.Errorf("a second import said %q, want %q", got, want)
	}
}
