package git

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/stdio"
)

// fakeGit is a git on a folder of its own that records its arguments and
// the variables a run's fetch must see, then fails.
func fakeGit(t *testing.T) (dir, calls string) {
	t.Helper()
	dir = t.TempDir()
	calls = filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$* prompt=$GIT_TERMINAL_PROMPT shell=$X_FROM_SHELL\" >> " + calls + "\necho 'fatal: no remote' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, calls
}

// A run's fetch runs the git on the run's PATH, with the run's variables
// and GIT_TERMINAL_PROMPT=0.
func TestFetchRunsWithTheRunsEnvironment(t *testing.T) {
	bin, calls := fakeGit(t)
	ctx := stdio.WithEnv(context.Background(), []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "X_FROM_SHELL=1"})
	out, err := Fetch(ctx, "", "origin", "main")
	if err == nil || !strings.Contains(string(out), "fatal: no remote") {
		t.Fatalf("Fetch = %q, %v; want the fake's failure", out, err)
	}
	b, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("the run's git never ran: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != "fetch --quiet origin main prompt=0 shell=1" {
		t.Errorf("git saw %q", got)
	}
}

// git worktree add's output goes to the run's output, each stream to its
// own, not to this process's.
func TestAWorktreeAddWritesToTheRunsOutput(t *testing.T) {
	repo := newRepo(t)
	var out, errOut bytes.Buffer
	ctx := stdio.WithOutput(context.Background(), &out, &errOut)
	path := filepath.Join(t.TempDir(), "w")
	if err := WorktreeAddNew(ctx, repo, path, "feat-x"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "Preparing worktree") {
		t.Errorf("stderr = %q, want git's Preparing worktree", errOut.String())
	}
	if !strings.Contains(out.String()+errOut.String(), "HEAD is now at") {
		t.Errorf("output = %q, %q; want git's HEAD line", out.String(), errOut.String())
	}
	if err := WorktreeRemove(ctx, path); err != nil {
		t.Fatal(err)
	}
}

// Every git call runs the git on the run's PATH, with the run's
// variables: a variable only the caller's environment has reaches each.
func TestEveryGitCallRunsWithTheRunsEnvironment(t *testing.T) {
	bin, calls := fakeGit(t)
	ctx := stdio.WithEnv(context.Background(), []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "X_FROM_SHELL=1"})
	// A scratch repo and worktree path, so no git, the fake or a real one,
	// ever acts on the repo the test runs in.
	repo, w := newRepo(t), filepath.Join(t.TempDir(), "w")
	for name, call := range map[string]func(){
		"RefExists":         func() { RefExists(ctx, repo, "main") },
		"Commit":            func() { _, _ = Commit(ctx, repo, "HEAD") },
		"ShowRefExists":     func() { ShowRefExists(ctx, repo, "refs/heads/main") },
		"LocalBranchExists": func() { LocalBranchExists(ctx, repo, "main") },
		"Upstream":          func() { _, _ = Upstream(ctx, repo, "main") },
		"IsAncestor":        func() { IsAncestor(ctx, repo, "a", "b") },
		"DeleteBranch":      func() { _, _ = DeleteBranch(ctx, repo, "feat-x") },
		"RenameBranch":      func() { _, _ = RenameBranch(ctx, repo, "feat-x", "feat-y") },
		"WorktreeRepair":    func() { _, _ = WorktreeRepair(ctx, repo, w) },
		"CommonDir":         func() { _, _ = CommonDir(ctx, "") },
		"RemoteURL":         func() { _, _ = RemoteURL(ctx, repo) },
		"StatusPorcelain":   func() { _, _ = StatusPorcelain(ctx, repo) },
		"UnpushedCount":     func() { _, _ = UnpushedCount(ctx, repo) },
		"OnBranch":          func() { OnBranch(ctx, repo) },
		"LastCommitUnix":    func() { _, _ = LastCommitUnix(ctx, repo) },
		"WorktreeAddNew":    func() { _ = WorktreeAddNew(ctx, repo, w, "feat-x") },
	} {
		if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		call()
		b, err := os.ReadFile(calls)
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(b)), "shell=1") {
			t.Errorf("%s: the run's git saw %q (%v), want the run's variable", name, b, err)
		}
	}
}
