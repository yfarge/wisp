package trash

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// remoteRepos makes a bare origin with one commit on main, a clone of it
// (the main checkout), and a second clone, "teammate", that can push to
// origin behind the first one's back.
func remoteRepos(t *testing.T) (dir, clone, teammate string) {
	t.Helper()
	dir = t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	clone, teammate = filepath.Join(dir, "clone"), filepath.Join(dir, "teammate")
	gitIn(t, dir, "init", "--bare", "-b", "main", origin)
	gitIn(t, dir, "clone", "-q", origin, clone)
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, clone, "push", "-q", "-u", "origin", "main")
	gitIn(t, dir, "clone", "-q", origin, teammate)
	return dir, clone, teammate
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
