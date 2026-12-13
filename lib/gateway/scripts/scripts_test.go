// gateway/scripts/scripts_test.go
package scripts

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunNoHooks(t *testing.T) {
	err := Run("teardown", nil, nil, "/tmp", Env{})
	if err != nil {
		t.Errorf("Run() with nil hooks: %v", err)
	}
}

func TestRunGlobalOnly(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")

	global := []string{"touch " + marker}

	err := Run("teardown", global, nil, dir, Env{Name: "test"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	if _, err := os.Stat(marker); err != nil {
		t.Error("global hook did not run")
	}
}

func TestRunGlobalThenRepo(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "order.log")

	global := []string{"echo global >> " + logFile}
	repo := []string{"echo repo >> " + logFile}

	err := Run("teardown", global, repo, dir, Env{Name: "test"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	data, _ := os.ReadFile(logFile)
	got := string(data)
	if got != "global\nrepo\n" {
		t.Errorf("execution order = %q, want 'global\\nrepo\\n'", got)
	}
}

func TestRunAbortsOnFailure(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "should-not-exist")

	global := []string{
		"exit 1",
		"touch " + marker,
	}

	err := Run("teardown", global, nil, dir, Env{Name: "test"})
	if err == nil {
		t.Fatal("Run() expected error on failing hook")
	}
	if want := "teardown command failed (exit 1): exit status 1"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}

	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("second hook ran after first failed")
	}
}

func TestRunSetsEnvVars(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "env.txt")

	global := []string{
		"echo $WISP_NAME $WISP_REPO > " + outFile,
	}

	env := Env{
		Name:         "my-ws",
		Repo:         "github.com/acme/app",
		WorktreePath: "/tmp/wt",
		SessionName:  "app/my-ws",
	}

	err := Run("teardown", global, nil, dir, env)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	data, _ := os.ReadFile(outFile)
	got := string(data)
	if got != "my-ws github.com/acme/app\n" {
		t.Errorf("env vars = %q", got)
	}
}

func TestResolve(t *testing.T) {
	global := map[string][]string{
		"after-worktree-create": {"echo global"},
	}
	repo := map[string][]string{
		"after-worktree-create": {"npm install"},
	}

	g, r := Resolve("after-worktree-create", global, repo)
	if len(g) != 1 || g[0] != "echo global" {
		t.Errorf("global = %v", g)
	}
	if len(r) != 1 || r[0] != "npm install" {
		t.Errorf("repo = %v", r)
	}

	// Non-existent event returns nil
	g2, r2 := Resolve("nonexistent", global, repo)
	if g2 != nil || r2 != nil {
		t.Errorf("nonexistent event: global=%v, repo=%v", g2, r2)
	}
}

func TestRunWrapsEachCommandWithExec(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "wrapped")
	// "env HOOK_WRAPPED=1" stands in for "mise exec --": a prefix that
	// changes the environment the command runs in.
	err := Run("teardown", []string{`test "$HOOK_WRAPPED" = 1 && touch ` + marker}, nil, dir, Env{Exec: "env HOOK_WRAPPED=1"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the command didn't run inside the exec prefix")
	}
}

func TestVarsCarryTheNumberOnceThereIsOne(t *testing.T) {
	has := func(e Env, v string) bool {
		for _, x := range e.Vars() {
			if x == v {
				return true
			}
		}
		return false
	}
	if !has(Env{Number: 4}, "WISP_NUMBER=4") {
		t.Error("WISP_NUMBER=4 missing")
	}
	for _, v := range (Env{}).Vars() {
		if strings.HasPrefix(v, "WISP_NUMBER=") {
			t.Errorf("no number yet, but %s", v)
		}
	}
}

func TestVarsCarryTheOldNameOnARename(t *testing.T) {
	vars := strings.Join(Env{Name: "b", OldName: "a"}.Vars(), " ")
	if !strings.Contains(vars, "WISP_OLD_NAME=a") {
		t.Errorf("vars = %s", vars)
	}
	if strings.Contains(strings.Join(Env{Name: "b"}.Vars(), " "), "WISP_OLD_NAME") {
		t.Error("WISP_OLD_NAME set outside a rename")
	}
}

func TestVarsIncludeTaskDisplayID(t *testing.T) {
	if vars := strings.Join(Env{Name: "n", TaskDisplayID: "3qmlt4wf"}.Vars(), " "); !strings.Contains(vars, "WISP_TASK_DISPLAY_ID=3qmlt4wf") {
		t.Errorf("vars = %s", vars)
	}
	if strings.Contains(strings.Join(Env{Name: "n"}.Vars(), " "), "WISP_TASK_DISPLAY_ID") {
		t.Error("WISP_TASK_DISPLAY_ID set with no display id")
	}
}

func TestInheritedDropsTaskDisplayID(t *testing.T) {
	t.Setenv("WISP_TASK_DISPLAY_ID", "other")
	const script = `echo "[$WISP_TASK_DISPLAY_ID]"`
	for _, c := range []struct{ id, want string }{{"3qmlt4wf", "[3qmlt4wf]"}, {"", "[]"}} {
		out, err := command(context.Background(), script, t.TempDir(), Env{Name: "new", TaskDisplayID: c.id}).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(out)); got != c.want {
			t.Errorf("TaskDisplayID %q: hook saw %s, want %s", c.id, got, c.want)
		}
	}
}

const testTaskQid = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"

func TestVarsCarryTheTaskQid(t *testing.T) {
	vars := strings.Join(Env{Name: "n", TaskQID: testTaskQid, TaskDisplayID: "k7wq2m3x"}.Vars(), " ")
	for _, want := range []string{"WISP_TASK_QID=" + testTaskQid, "WISP_TASK_DISPLAY_ID=k7wq2m3x"} {
		if !strings.Contains(vars, want) {
			t.Errorf("vars = %s, want %s", vars, want)
		}
	}
	if strings.Contains(strings.Join(Env{Name: "n"}.Vars(), " "), "WISP_TASK_QID") {
		t.Error("WISP_TASK_QID set with no qid")
	}
}

func TestAScriptSeesItsOwnTaskQid(t *testing.T) {
	t.Setenv("WISP_TASK_QID", "other")
	out, err := command(context.Background(), `echo "[$WISP_TASK_QID]"`, t.TempDir(), Env{Name: "new", TaskQID: testTaskQid}).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), "["+testTaskQid+"]"; got != want {
		t.Errorf("script saw %s, want %s", got, want)
	}
}

// wisp runs inside a worktree, so its own environment carries that
// worktree's WISP_* variables. A hook for another worktree mustn't see them.
func TestCommandDropsInheritedWispVars(t *testing.T) {
	t.Setenv("WISP_NUMBER", "3")
	t.Setenv("WISP_OLD_NAME", "stale")
	t.Setenv("WISP_TMUX_SOCKET", "sock") // a setting, which hooks keep
	out, err := command(context.Background(), `echo "[$WISP_NUMBER][$WISP_OLD_NAME][$WISP_NAME][$WISP_TMUX_SOCKET]"`, t.TempDir(), Env{Name: "new"}).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "[][][new][sock]" {
		t.Errorf("hook saw %s, want [][][new][sock]", got)
	}
}

func TestHookEnvUnchanged(t *testing.T) {
	t.Setenv("WISP_NUMBER", "9")
	t.Setenv("WISP_NAME", "stale")
	t.Setenv("WISP_TMUX_SOCKET", "sock")
	t.Setenv("KEEP_ME", "yes")
	env := Env{Name: "n", Repo: "r", WorktreePath: "/w", SessionName: "s", Number: 2, OldName: "o"}
	wantVars := []string{"WISP_NAME=n", "WISP_REPO=r", "WISP_WORKTREE_PATH=/w", "WISP_SESSION_NAME=s", "WISP_NUMBER=2", "WISP_OLD_NAME=o"}
	if got := env.Vars(); !slices.Equal(got, wantVars) {
		t.Errorf("Vars() = %v, want %v", got, wantVars)
	}

	cmd := command(context.Background(), "true", t.TempDir(), env)
	if n := len(cmd.Env); n < len(wantVars) || !slices.Equal(cmd.Env[n-len(wantVars):], wantVars) {
		t.Fatalf("command env doesn't end with the WISP_* variables: %v", cmd.Env)
	}
	inherited := cmd.Env[:len(cmd.Env)-len(wantVars)]
	for _, kv := range inherited {
		for _, v := range worktreeVars {
			if strings.HasPrefix(kv, v+"=") {
				t.Errorf("inherited environment kept %s", kv)
			}
		}
	}
	for _, want := range []string{"KEEP_ME=yes", "WISP_TMUX_SOCKET=sock"} {
		if !slices.Contains(inherited, want) {
			t.Errorf("inherited environment lost %s", want)
		}
	}
}

func TestExitCode(t *testing.T) {
	err := exec.Command("sh", "-c", "exit 3").Run()
	if c, ok := ExitCode(err); !ok || c != 3 {
		t.Errorf("ExitCode = %d, %v, want 3, true", c, ok)
	}
	if _, ok := ExitCode(errors.New("x")); ok {
		t.Error("a plain error has no exit code")
	}
	if _, ok := ExitCode(nil); ok {
		t.Error("nil has no exit code")
	}
}

// RunContext runs its script in a process group of its own. At the
// deadline it ends that group, so a process the script started in the
// background goes too. It never signals this test's own group.
func TestRunContextEndsItsGroupAtTheDeadline(t *testing.T) {
	dir := t.TempDir()
	script := `sleep 30 & echo $! > bg; ps -o pgid= -p $$ | tr -d ' ' > pgid; echo $$ > sh; wait`
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := RunContext(ctx, "teardown", []string{script}, nil, dir, Env{Name: "test"})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "teardown command failed") {
		t.Errorf("RunContext = %v, want a teardown failure wrapping the deadline", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("RunContext took %v; want it to end at the deadline", took)
	}
	pids := map[string]int{}
	for _, name := range []string{"bg", "pgid", "sh"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("the script didn't write %s before its deadline: %v", name, err)
		}
		if pids[name], err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil {
			t.Fatalf("%s = %q: %v", name, b, err)
		}
	}
	if pids["pgid"] != pids["sh"] || pids["pgid"] == syscall.Getpgrp() {
		t.Errorf("the script's group is %d (its pid %d, this test's group %d); want a group of its own",
			pids["pgid"], pids["sh"], syscall.Getpgrp())
	}
	for _, name := range []string{"sh", "bg"} {
		if !gone(t, pids[name]) {
			t.Errorf("%s (pid %d) still runs after the deadline", name, pids[name])
		}
	}
}

// gone waits up to 5s for pid to be gone; a zombie counts as gone.
func gone(t *testing.T, pid int) bool {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if err != nil || strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			return true
		}
	}
	return false
}

func TestRunContextRunsLikeRunWithNoInput(t *testing.T) {
	dir := t.TempDir()
	global := []string{"cat > stdin; echo global >> order"}
	repo := []string{`echo "$WISP_NAME" >> order`, "exit 3", "touch never"}
	err := RunContext(context.Background(), "teardown", global, repo, dir, Env{Name: "test"})
	if want := "teardown command failed (exit 3): exit status 3"; err == nil || err.Error() != want {
		t.Errorf("RunContext = %v, want %q", err, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "order")); string(b) != "global\ntest\n" {
		t.Errorf("order = %q, want global then repo", b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "stdin")); err != nil || len(b) != 0 {
		t.Errorf("stdin read %q, %v; want nothing", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "never")); err == nil {
		t.Error("a command ran after one failed")
	}
}

// In the foreground (InForeground), RunContext runs its commands as Run
// does: in this process's group, with its stdin, so a command can prompt
// and a terminal's Ctrl-C reaches it.
func TestRunContextInTheForegroundSharesWispsGroupAndStdin(t *testing.T) {
	dir := t.TempDir()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()

	script := `read answer; echo "$answer" > answer; ps -o pgid= -p $$ | tr -d ' ' > pgid`
	if err := RunContext(InForeground(context.Background()), "teardown", []string{script}, nil, dir, Env{Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "answer")); err != nil || string(b) != "yes\n" {
		t.Errorf("the command read %q, %v; want this process's stdin, yes", b, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "pgid"))
	if err != nil {
		t.Fatal(err)
	}
	if pgid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pgid != syscall.Getpgrp() {
		t.Errorf("the command's group is %d, want this process's, %d", pgid, syscall.Getpgrp())
	}
}

// InBackground undoes InForeground: RunContext runs its commands in a
// group of their own, with no stdin, though the ctx it was given was in
// the foreground.
func TestRunContextInBackgroundUndoesInForeground(t *testing.T) {
	dir := t.TempDir()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := w.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()

	script := `cat > answer; ps -o pgid= -p $$ | tr -d ' ' > pgid`
	ctx := InBackground(InForeground(context.Background()))
	if err := RunContext(ctx, "after-worktree-rename", []string{script}, nil, dir, Env{Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "answer")); err != nil || len(b) != 0 {
		t.Errorf("the command read %q, %v; want no stdin", b, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "pgid"))
	if err != nil {
		t.Fatal(err)
	}
	if pgid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pgid == syscall.Getpgrp() {
		t.Errorf("the command's group is this process's, %d; want one of its own", pgid)
	}
}

// In the foreground, a command past ctx's deadline is ended, and no later
// one runs; only the command's own process is signalled, never the group
// it shares with wisp.
func TestRunContextInTheForegroundEndsTheCommandAtTheDeadline(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(InForeground(context.Background()), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := RunContext(ctx, "teardown", []string{"exec sleep 30", "touch never"}, nil, dir, Env{})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "teardown command failed") {
		t.Errorf("RunContext = %v, want a teardown failure wrapping the deadline", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("RunContext took %v; want it to end at the deadline", took)
	}
	if _, err := os.Stat(filepath.Join(dir, "never")); err == nil {
		t.Error("a command ran after the deadline")
	}
}
