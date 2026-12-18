package claude

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The project folder Claude Code needs after a move follows Claude's
// folder names (moved from wisp rename's tests, unchanged), and
// LinkConversations links each, leaving a link already there, and gives
// what it couldn't link.
func TestLinkConversationsMovedUnchanged(t *testing.T) {
	tr := "/h/.claude/projects/-wt-cache-tab-backend/abc.jsonl"
	link, target, ok := projectLink(tr, "/wt/cache-tab", "/wt/fix-login")
	if !ok || target != "/h/.claude/projects/-wt-cache-tab-backend" || link != "/h/.claude/projects/-wt-fix-login-backend" {
		t.Errorf("link %q → %q, %v", link, target, ok)
	}
	// The folder itself, and one whose name has . and _, which become dashes too.
	if link, _, ok := projectLink("/h/p/-wt-cache-tab/i.jsonl", "/wt/cache-tab", "/wt/fix-login"); !ok || link != "/h/p/-wt-fix-login" {
		t.Errorf("the folder itself: %q, %v", link, ok)
	}
	if link, _, ok := projectLink("/h/p/-wt-a-b--claude/i.jsonl", "/wt/a_b", "/wt/c.d"); !ok || link != "/h/p/-wt-c-d--claude" {
		t.Errorf("with . and _: %q, %v", link, ok)
	}
	// A conversation started outside the folder isn't touched, nor a sibling sharing the prefix.
	for _, tr := range []string{"/h/p/-somewhere-else/i.jsonl", "/h/p/-wt-cache-tabbar/i.jsonl"} {
		if _, _, ok := projectLink(tr, "/wt/cache-tab", "/wt/fix-login"); ok {
			t.Errorf("linked %s", tr)
		}
	}
	if got := ProjectFolderName("/wt/a_b.c"); got != "-wt-a-b-c" {
		t.Errorf("ProjectFolderName = %q", got)
	}

	projects := t.TempDir()
	old, moved := "/wt/cache-tab", "/wt/fix-login"
	inBackend := filepath.Join(projects, ProjectFolderName(old+"/backend"), "a.jsonl")
	inFolder := filepath.Join(projects, ProjectFolderName(old), "b.jsonl")
	elsewhere := filepath.Join(projects, "-somewhere-else", "c.jsonl")
	for _, f := range []string{inBackend, inFolder, elsewhere} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A link there already stays as it is.
	kept := filepath.Join(projects, ProjectFolderName(moved))
	if err := os.Symlink("somewhere", kept); err != nil {
		t.Fatal(err)
	}
	if err := LinkConversations([]string{inBackend, inFolder, elsewhere}, old, moved); err != nil {
		t.Fatalf("LinkConversations = %v", err)
	}
	if got, err := os.Readlink(filepath.Join(projects, ProjectFolderName(moved+"/backend"))); err != nil || got != ProjectFolderName(old+"/backend") {
		t.Errorf("backend's folder links to %q (%v), want %s", got, err, ProjectFolderName(old+"/backend"))
	}
	if got, _ := os.Readlink(kept); got != "somewhere" {
		t.Errorf("the link there already points to %q now, want it left", got)
	}
	if entries, _ := os.ReadDir(projects); len(entries) != 5 {
		t.Errorf("projects holds %d entries, want 5: nothing linked for a conversation started elsewhere", len(entries))
	}

	// A link it can't make is its error, which names the folder.
	readOnly := t.TempDir()
	a := filepath.Join(readOnly, ProjectFolderName(old), "a.jsonl")
	if err := os.MkdirAll(filepath.Dir(a), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readOnly, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o755) })
	err := LinkConversations([]string{a}, old, moved)
	if want := "linking Claude's conversations in " + filepath.Dir(a) + ": "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("LinkConversations into a folder it can't write = %v, want it to start %q", err, want)
	}
}

// WarnLinks warns of each link LinkConversations couldn't make, a line
// each, and of nothing when it made them all.
func TestWarnLinksWarnsALineForEachLink(t *testing.T) {
	var out bytes.Buffer
	WarnLinks(&out, nil)
	WarnLinks(&out, errors.Join(errors.New("linking a: denied"), errors.New("linking b: denied")))
	if want := "wisp: warning: linking a: denied\nwisp: warning: linking b: denied\n"; out.String() != want {
		t.Errorf("WarnLinks wrote %q, want %q", out.String(), want)
	}
}
