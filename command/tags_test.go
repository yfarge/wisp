package command

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// command reads no @ws_session or @ws_pane: wispd reads them, through the
// domains, as qids. tmux.PaneInfo and tmux.ListPanes read them raw, so
// command calls neither, nor tmux.ListAllPanes: snapshots are captured by
// domain-session's snapshot.Capturer, which resolves each line through
// what it's given. The apps (the picker and its pick, the hooks and their
// taskhook among them) don't read the tags at all; wispd passes the tmux
// reads to the domains as values.
func TestTheAppsReadNoTags(t *testing.T) {
	raw := regexp.MustCompile(`@ws_session|@ws_pane|\btmux\.(PaneInfo|ListPanes|SessionOption|ListAllPanes)\(|\b(sessionTag|paneTag)\b`)
	var files []string
	for _, dir := range []string{".", "../apps"} {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && dir == "." && path != "." {
				return filepath.SkipDir // command's own files only
			}
			if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) < 40 {
		t.Fatalf("found only %d files to check: %v", len(files), files)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			code, _, _ := strings.Cut(line, "//")
			if raw.MatchString(code) {
				t.Errorf("%s:%d reads a tag: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
