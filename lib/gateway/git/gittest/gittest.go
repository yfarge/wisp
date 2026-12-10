package gittest

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// RemoteRepos makes a bare origin with one commit on main, a clone of it
// (the main checkout), and a second clone, "teammate", that can push to
// origin behind the first one's back.
func RemoteRepos(t testing.TB) (dir, clone, teammate string) {
	t.Helper()
	dir = t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	clone, teammate = filepath.Join(dir, "clone"), filepath.Join(dir, "teammate")
	Run(t, dir, "init", "--bare", "-b", "main", origin)
	Run(t, dir, "clone", "-q", origin, clone)
	Run(t, clone, "commit", "-q", "--allow-empty", "-m", "first")
	Run(t, clone, "push", "-q", "-u", "origin", "main")
	Run(t, dir, "clone", "-q", origin, teammate)
	return dir, clone, teammate
}

// Run runs git in dir with a committer set, fails the test if git fails,
// and returns its trimmed output.
func Run(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Exec runs git in dir as it is configured, and fails the test if git fails.
func Exec(t testing.TB, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %s", args, out)
	}
}

// Try runs git in dir and returns its output and error, for a test that
// expects git to fail.
func Try(dir string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
}
