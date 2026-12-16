package e2e

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// wispIn runs the built wisp in dir with the test's environment, which
// testkit.IsolatedState set, and gives what it wrote on stdout and stderr
// and its exit code.
func wispIn(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(testkit.Wisp(t), args...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		t.Fatalf("wisp %v: %v", args, err)
	}
	return out.String(), errOut.String(), code
}

// failsSaying runs the built wisp in dir and checks that it failed as main
// says an error: exit 1, nothing on stdout, and want after "wisp: " on
// stderr.
func failsSaying(t *testing.T, dir, want string, args ...string) {
	t.Helper()
	stdout, stderr, code := wispIn(t, dir, args...)
	if code != 1 || stdout != "" || stderr != "wisp: "+want+"\n" {
		t.Errorf("wisp %v: exit %d, stdout %q, stderr %q; want exit 1 and wisp: %q", args, code, stdout, stderr, want)
	}
}

// recordTask records a task named name in w's store with one worktree of
// backend whose folder is never made.
func recordTask(t *testing.T, w testkit.Wispd, name string) {
	t.Helper()
	recordTaskOf(t, w, name, "backend")
}

// recordTaskOf records a task named name in w's store with a worktree of
// each repo, whose folders are never made, and returns the task's folder.
func recordTaskOf(t *testing.T, w testkit.Wispd, name string, repos ...string) string {
	t.Helper()
	st, err := sqlite.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	folder := filepath.Join(w.Home, "tasks", name)
	for _, r := range repos {
		wt := &task.Worktree{Name: name, Repo: "github.com/acme/" + r, RepoName: r, Path: filepath.Join(folder, r)}
		if err := addtest.Record(st, wt, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}
