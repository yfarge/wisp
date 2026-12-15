package command

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// RunTmuxInit stops at the first step that fails, in order.
func TestTmuxInitStopsAtTheFirstFailingStep(t *testing.T) {
	isolatedState(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nn=0\nwhile read _; do n=$((n+1)); done < " + log + "\n[ $n -ge 3 ] && { echo boom >&2; exit 1; }\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := RunTmuxInit(nil); err == nil {
		t.Fatal("RunTmuxInit with a tmux that fails on its third call: no error")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n != 3 {
		t.Errorf("tmux was called %d times, want 3 (the steps after the failure must not run):\n%s", n, data)
	}
}

// A task with no recorded panes has nothing to explain.
func TestExplainATaskWithNoPanesIsNotFound(t *testing.T) {
	isolatedState(t)
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	addtest.Worktree(t, st, "backend", "A")
	st.Close()
	codeErr(t, RunExplain([]string{"A"}), errs.NotFound, "no panes recorded for A")
}

// withStdin gives the test a stdin of text, as Claude Code gives a hook
// its event's JSON.
func withStdin(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

// A status problem must not get in the agent's way: wisp hook fails only
// on its usage.
func TestHookOnlyFailsOnItsUsage(t *testing.T) {
	isolatedState(t)
	usageErr(t, RunHook(nil), "usage: wisp hook claude <event>")

	withStdin(t, "{}")
	if err := RunHook([]string{"claude", "Stop"}); err != nil {
		t.Errorf("RunHook with no $TMUX_PANE = %v, want nil", err)
	}

	// A file where the state folder should be: wisp.db can't be opened.
	notAFolder := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(notAFolder, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", notAFolder)
	t.Setenv("TMUX_PANE", "%1")
	withStdin(t, "{}")
	if err := RunHook([]string{"claude", "Stop"}); err != nil {
		t.Errorf("RunHook with a state folder that can't be opened = %v, want nil", err)
	}
}

// The hook posts only the events wisp acts on (claude.SignalOf): a
// PreToolUse of Bash sends wispd nothing, one of AskUserQuestion sends its
// envelope.
func TestAPlainPreToolUsePostsNothing(t *testing.T) {
	for _, c := range []struct {
		tool  string
		posts int
	}{
		{"Bash", 0},
		{"AskUserQuestion", 1},
	} {
		t.Run(c.tool, func(t *testing.T) {
			posts := 0
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == wire.PathHooks+"claude" {
					posts++
				}
				_ = json.NewEncoder(w).Encode(wire.HookAnswer{})
			})
			ht := newHookTest(t, h, time.Second)
			ht.envMap["TMUX_PANE"] = "%5"
			reach := func() (hookReach, error) { return ht.reach, nil }
			in := strings.NewReader(`{"session_id":"C","tool_name":"` + c.tool + `"}`)
			if err := runHook("PreToolUse", in, reach, paneIn("/tmp/tmux-test/default")); err != nil {
				t.Fatal(err)
			}
			if posts != c.posts {
				t.Errorf("PreToolUse of %s posted %d envelopes, want %d", c.tool, posts, c.posts)
			}
			if ids := ht.spooled(); len(ids) != 0 {
				t.Errorf("spooled %v, want nothing", ids)
			}
		})
	}
}

func TestPaneStatusOutsideAPaneIsNotFound(t *testing.T) {
	isolatedState(t)
	codeErr(t, RunPane([]string{"status", "working"}), errs.NotFound, "not in a tmux pane (no $TMUX_PANE); pass --pane")
	codeErr(t, RunPane([]string{"set-resume", "--", "claude"}), errs.NotFound, "not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
}

// Claude's env file ends up with one export WISP_AGENT= line, after
// what it holds, and only of a token that works: wispd isn't asked while
// the file's token holds the pane's agent. A line whose token doesn't is
// removed first, and stays removed when wispd gives no token (a 409, or
// wispd down), so the parent check decides. An answer that isn't a token
// writes nothing. The file is 0600, whoever made it.
func TestWriteClaudeTokenKeepsOnlyATokenThatWorks(t *testing.T) {
	issue := func() string {
		tok, _, err := agentcaller.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	tok, holding, dead := issue(), issue(), issue()
	conflict := &wire.Error{Code: string(errs.Conflict), Message: "agent x already holds a token"}
	for _, c := range []struct {
		name, before string
		missing      bool
		mode         os.FileMode
		answer       string
		answerErr    error
		asks         bool
		after        string
		fails        bool
	}{
		{name: "no file yet", missing: true, answer: tok, asks: true, after: "export WISP_AGENT=" + tok + "\n"},
		{name: "other lines", before: "export A=1\nexport B=2", answer: tok, asks: true, after: "export A=1\nexport B=2\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a file Claude made 0644", before: "export A=1\n", mode: 0o644, answer: tok, asks: true, after: "export A=1\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a token that holds", before: "export A=1\nexport WISP_AGENT=" + holding + "\n", asks: false, after: "export A=1\nexport WISP_AGENT=" + holding + "\n"},
		{name: "a dead token", before: "export A=1\nexport WISP_AGENT=" + dead + "\nexport B=2\n", answer: tok, asks: true, after: "export A=1\nexport B=2\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a dead token after one that holds", before: "export WISP_AGENT=" + holding + "\nexport WISP_AGENT=" + dead + "\n", asks: false, after: "export WISP_AGENT=" + holding + "\n"},
		{name: "a dead token before one that holds", before: "export WISP_AGENT=" + dead + "\nexport A=1\nexport WISP_AGENT=" + holding + "\n", asks: false, after: "export A=1\nexport WISP_AGENT=" + holding + "\n"},
		{name: "a dead token and a 409", before: "export A=1\nexport WISP_AGENT=" + dead + "\n", answerErr: conflict, asks: true, after: "export A=1\n", fails: true},
		{name: "a dead token and wispd down", before: "export WISP_AGENT=" + dead + "\nexport A=1", answerErr: errors.New("dial unix wispd.sock: connect: no such file or directory"), asks: true, after: "export A=1", fails: true},
		{name: "wispd fails", before: "export A=1\n", answerErr: conflict, asks: true, after: "export A=1\n", fails: true},
		{name: "not a token", before: "", answer: "x; touch y", asks: true, after: "", fails: true},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "claude-env.sh")
		if !c.missing {
			mode := c.mode
			if mode == 0 {
				mode = 0o600
			}
			if err := os.WriteFile(file, []byte(c.before), mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(file, mode); err != nil { // past the umask
				t.Fatal(err)
			}
		}
		asked := false
		err := writeClaudeToken(file, func(t string) bool { return t == holding }, func() (string, error) { asked = true; return c.answer, c.answerErr })
		if asked != c.asks || (err != nil) != c.fails {
			t.Errorf("%s: asked %v, err %v; want asked %v, fails %v", c.name, asked, err, c.asks, c.fails)
		}
		if err != nil && c.answer != "" && strings.Contains(err.Error(), c.answer) {
			t.Errorf("%s: the error %q holds wispd's answer", c.name, err)
		}
		got, rerr := os.ReadFile(file)
		if rerr != nil {
			t.Errorf("%s: %v", c.name, rerr)
		}
		if string(got) != c.after {
			t.Errorf("%s: Claude's env file is %q, want %q", c.name, got, c.after)
		}
		if fi, err := os.Stat(file); err == nil && strings.Contains(c.after, "WISP_AGENT") && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: Claude's env file is %v, want 0600", c.name, fi.Mode().Perm())
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("%s: the folder holds %d files, want only Claude's env file", c.name, len(left))
		}
	}
}

// tokenForClaude asks nothing for a Claude that holds a token already
// (WISP_AGENT: /own refuses a caller that sends one), or that has no env
// file. A wrapped Claude's env file still loses each line whose token
// doesn't hold, and keeps one that does: its own token, sourced by
// Claude's Bash, is then the one that works. It logs why Claude has no
// token, except a 409: the pane's agent holds one already, which a
// /clear with a new env file meets.
func TestTokenForClaudeAsksOnlyWithoutATokenAndLogsNoConflict(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const own, dead = "wa1.its.own", "wa1.dead.token"
	holdsOwn := func(tok string) bool { return tok == own }
	for _, c := range []struct {
		name, hookToken, before, after string
	}{
		{"a Claude holding a token, with no line", own, "export A=1\n", "export A=1\n"},
		{"a Claude holding a token, with its own line", own, "export A=1\nexport WISP_AGENT=" + own + "\n", "export A=1\nexport WISP_AGENT=" + own + "\n"},
		{"a Claude holding a token, with a dead line", own, "export WISP_AGENT=" + dead + "\nexport A=1\n", "export A=1\n"},
		{"a Claude holding a token, with its own line and a dead one", own, "export WISP_AGENT=" + own + "\nexport WISP_AGENT=" + dead + "\n", "export WISP_AGENT=" + own + "\n"},
		{"a Claude holding a dead token", dead, "export WISP_AGENT=" + dead + "\nexport A=1\n", "export A=1\n"},
	} {
		file := filepath.Join(t.TempDir(), "claude-env.sh")
		if err := os.WriteFile(file, []byte(c.before), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{"CLAUDE_ENV_FILE": file, actor.EnvToken: c.hookToken}
		asked := false
		tokenForClaude(func(k string) string { return env[k] }, holdsOwn, func() (string, error) { asked = true; return "", nil })
		if asked {
			t.Errorf("%s: wispd was asked", c.name)
		}
		if b, _ := os.ReadFile(file); string(b) != c.after {
			t.Errorf("%s: Claude's env file is %q, want %q", c.name, b, c.after)
		}
	}
	asked := false
	tokenForClaude(func(string) string { return "" }, holdsOwn, func() (string, error) { asked = true; return "", nil })
	if asked {
		t.Error("no env file: wispd was asked")
	}

	file := filepath.Join(t.TempDir(), "claude-env.sh")
	never := func(string) bool { return false }
	env := map[string]string{"CLAUDE_ENV_FILE": file}
	tokenForClaude(func(k string) string { return env[k] }, never, func() (string, error) {
		return "", &wire.Error{Code: string(errs.Conflict), Message: "agent x already holds a token"}
	})
	if b, _ := os.ReadFile(hookLog()); strings.Contains(string(b), "giving Claude its wisp token") {
		t.Errorf("a 409 is logged:\n%s", b)
	}
	tokenForClaude(func(k string) string { return env[k] }, never, func() (string, error) {
		return "", &wire.Error{Code: string(errs.NotFound), Message: "the caller isn't an open agent's process"}
	})
	if b, _ := os.ReadFile(hookLog()); !strings.Contains(string(b), "giving Claude its wisp token: not_found: ") {
		t.Errorf("hook.log = %q, want why Claude has no token", b)
	}
}

// A symlinked env file is left alone: wisp doesn't read it, rewrite it,
// append to it or change its target's mode. hook.log says why, without
// the token.
func TestASymlinkedClaudeEnvFileIsLeftAlone(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	tok, _, err := agentcaller.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target, link := filepath.Join(dir, "elsewhere.sh"), filepath.Join(dir, "claude-env.sh")
	const was = "export A=1\nexport WISP_AGENT=wa1.dead.token\n"
	if err := os.WriteFile(target, []byte(was), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil { // past the umask
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	unchanged := func(what string) {
		t.Helper()
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: Claude's env file is %v (%v), want the symlink left", what, fi.Mode(), err)
		}
		if b, _ := os.ReadFile(target); string(b) != was {
			t.Errorf("%s: the link's target holds %q, want %q", what, b, was)
		}
		if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: the link's target is %v (%v), want 0644", what, fi.Mode().Perm(), err)
		}
	}

	env := map[string]string{"CLAUDE_ENV_FILE": link}
	asked := false
	tokenForClaude(func(k string) string { return env[k] }, func(string) bool { return false }, func() (string, error) { asked = true; return tok, nil })
	unchanged("SessionStart")
	if asked {
		t.Error("wispd was asked for a token for a symlinked env file")
	}
	if b, _ := os.ReadFile(hookLog()); !strings.Contains(string(b), "giving Claude its wisp token: ") || !strings.Contains(string(b), "symlink") || strings.Contains(string(b), tok) {
		t.Errorf("hook.log = %q, want why Claude has no token, without the token", b)
	}

	if err := appendLine(link, "export WISP_AGENT="+tok+"\n"); err == nil || strings.Contains(err.Error(), tok) {
		t.Errorf("appendLine to a symlink = %v, want an error without the token", err)
	}
	unchanged("appendLine")
}
