package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRealResolvesWhatExists(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct{ in, want string }{
		"a symlink":                {link, real},
		"a missing path in a link": {filepath.Join(link, "gone", "x"), filepath.Join(real, "gone", "x")},
		"an unclean path":          {filepath.Join(link, "a", ".."), real},
		"a real path":              {real, real},
	}
	for name, c := range cases {
		if got := Real(c.in); got != c.want {
			t.Errorf("%s: Real(%q) = %q, want %q", name, c.in, got, c.want)
		}
	}
	if got := Real("/"); got != "/" {
		t.Errorf("Real(/) = %q", got)
	}
}

func TestInsideIsStrict(t *testing.T) {
	cases := []struct {
		path, root string
		want       bool
	}{
		{"/a/b/c", "/a/b", true},
		{"/a/b/c", "/a/b/", true},
		{"/a/b", "/a/b", false},
		{"/a/bc", "/a/b", false},
		{"/a", "/a/b", false},
		{"/a/b/../c", "/a/b", false},
		{"/home/me/worktrees/backend/feat", "/home/me/worktrees/", true},
		{"/home/me/worktrees/backend", "/home/me/worktrees/", true},
		{"/home/me/worktrees", "/home/me/worktrees/", false},
		{"/home/me/worktrees-old/x", "/home/me/worktrees/", false},
		{"/home/me/worktrees/../code/x", "/home/me/worktrees/", false},
		{"/home/me", "/home/me/worktrees/", false},
		{"", "/a", false},
		{"/a", "", false},
	}
	for _, c := range cases {
		if got := Inside(c.path, c.root); got != c.want {
			t.Errorf("Inside(%q, %q) = %v, want %v", c.path, c.root, got, c.want)
		}
	}
}

func TestMovedOnlyMovesWhatIsInsideTheFolder(t *testing.T) {
	cases := []struct{ p, want string }{
		{"/wt/feat-1", "/wt/feat-2"},
		{"/wt/feat-1/backend/apps", "/wt/feat-2/backend/apps"},
		{"/wt/feat-10/backend", "/wt/feat-10/backend"}, // a sibling sharing the prefix
		{"/elsewhere", "/elsewhere"},
		{"", ""},
	}
	for _, c := range cases {
		if got := Moved(c.p, "/wt/feat-1", "/wt/feat-2"); got != c.want {
			t.Errorf("Moved(%q) = %q, want %q", c.p, got, c.want)
		}
	}
}
