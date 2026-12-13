package command

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/wire"
)

// realBudget is the environment that gives a sandbox's hooks the real
// hook budget, for the tests of the miss path (F5).
var realBudget = []string{"WISP_TEST_HOOK_BUDGET="}

// wispSessionPane tags the sandbox's keep session as a wisp task's, with
// no wispd needed, and gives its pane: a hook there has a task to post.
func (s *sandbox) wispSessionPane() string {
	s.t.Helper()
	s.tmux("set-option", "-t", "keep", "@ws_session", fakeTask(1))
	return s.tmux("display-message", "-p", "-t", "=keep:", "#{pane_id}")
}

// spooled is the envelopes in the sandbox's spool/new, as written.
func (s *sandbox) spooled() []string {
	s.t.Helper()
	dir := s.path("state/wisp/spool/new")
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			s.t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

// envelopeOf reads a spooled envelope.
func envelopeOf(t *testing.T, text string) wire.HookEnvelope {
	t.Helper()
	var e wire.HookEnvelope
	if err := json.Unmarshal([]byte(text), &e); err != nil {
		t.Fatalf("a spooled envelope: %v\n%s", err, text)
	}
	return e
}

// With no wispd, a hook spools its envelope, kicks launchd and exits 0,
// saying nothing. A second hook straight after spools too, and doesn't
// kick again: the kick waits 2 s. The two run one after the other: two at
// once could both kick, which is harmless (F23).
func TestAHookWithWispdDownSpoolsAndExitsZero(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	pane := s.wispSessionPane()
	env := append([]string{"TMUX_PANE=" + pane}, realBudget...)
	stdout, stderr, code := s.wispSplit("hook", s.home, env, `{"session_id":"C"}`, "hook", "claude", "Stop")
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("wisp hook claude Stop = %d, stdout %q, stderr %q; want 0 and nothing", code, stdout, stderr)
	}
	got := s.spooled()
	if len(got) != 1 {
		t.Fatalf("spool/new holds %d envelopes, want 1", len(got))
	}
	if e := envelopeOf(t, got[0]); e.Harness != "claude" || e.Event != "Stop" || e.Pane != pane || e.TmuxSocket == "" {
		t.Errorf("the spooled envelope is %+v, want Stop in %s with its tmux server", e, pane)
	}
	s.launchctl.WaitCalls(1)
	marker := s.path("state/wisp/spool/kicked")
	first, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, code := s.wispSplit("hook", s.home, env, `{"session_id":"C"}`, "hook", "claude", "Stop"); code != 0 {
		t.Fatalf("the second hook exited %d", code)
	}
	if n := len(s.spooled()); n != 2 {
		t.Errorf("spool/new holds %d envelopes, want 2", n)
	}
	if again, err := os.Stat(marker); err != nil || !again.ModTime().Equal(first.ModTime()) {
		t.Errorf("the second hook kicked again (%v)", err)
	}
	if n := s.launchctl.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once: %v", n, s.launchctl.Calls())
	}
}

// A hook reaches wispd, which applies it: the hook never opens the store.
func TestAHookThroughWispdSetsStatus(t *testing.T) {
	s, pane := featPane(t)
	s.cliEnv = []string{"WISP_FORBID_STORE=1"}
	stdout, stderr, code := s.wispSplit("hook", s.home, []string{"TMUX_PANE=" + pane}, `{"session_id":"C"}`, "hook", "claude", "Stop")
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("wisp hook claude Stop = %d, stdout %q, stderr %q; want 0 and nothing", code, stdout, stderr)
	}
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("status = %q, want done", got)
	}
	if got := s.spooled(); len(got) != 0 {
		t.Errorf("spool/new holds %d envelopes, want none", len(got))
	}
}

// wisp pane register, which tmux runs for each new pane, spools too when
// wispd is down.
func TestPaneRegisterSpoolsWhenWispdIsDown(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	pane := s.wispSessionPane()
	stdout, stderr, code := s.wispSplit("pane register", s.home, realBudget, "", "pane", "register", pane)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("wisp pane register = %d, stdout %q, stderr %q; want 0 and nothing", code, stdout, stderr)
	}
	got := s.spooled()
	if len(got) != 1 {
		t.Fatalf("spool/new holds %d envelopes, want 1", len(got))
	}
	if e := envelopeOf(t, got[0]); e.Harness != wire.HarnessWisp || e.Event != wire.EventPaneRegister || e.Pane != pane {
		t.Errorf("the spooled envelope is %+v, want pane-register of %s", e, pane)
	}
	s.launchctl.WaitCalls(1)
}

// A wispd without the hook route, as 7b-2's, answers 404: the hook
// spools for a wispd that has it (F10).
func TestAHookToAWispdWithoutTheRouteSpools(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	pane := s.wispSessionPane()
	if err := os.MkdirAll(filepath.Dir(s.socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", s.socket())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no route for " + r.Method + " " + r.URL.Path})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	if _, _, code := s.wispSplit("hook", s.home, []string{"TMUX_PANE=" + pane}, `{"session_id":"C"}`, "hook", "claude", "Stop"); code != 0 {
		t.Fatalf("wisp hook exited %d, want 0", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || asked[0] != "POST /v1/hooks/claude" {
		t.Errorf("the old wispd was asked %v, want the hook once", asked)
	}
	if n := len(s.spooled()); n != 1 {
		t.Errorf("spool/new holds %d envelopes, want 1", n)
	}
}

// A hook's envelope never holds a token's secret: not the hook's own
// WISP_AGENT, which it names by agent id only, nor those of Claude's env
// file, whose lines a miss removes. Neither the spool nor wispd's log,
// once it applies it, holds one (F2).
func TestASpooledHookHoldsNoSecret(t *testing.T) {
	s, pane := featPane(t)
	s.stopWispd()
	s.noDaemon = true // until the hook has spooled
	issue := func() (tok, id, secret string) {
		tok, _, err := agentcaller.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		id, secret, _ = agentcaller.Parse(tok)
		return tok, id, secret
	}
	own, ownID, ownSecret := issue()
	inFile, _, fileSecret := issue()
	s.write("claude-env.sh", "export A=1\nexport WISP_AGENT="+inFile+"\n")
	env := append([]string{"TMUX_PANE=" + pane, "WISP_AGENT=" + own, "CLAUDE_ENV_FILE=" + s.path("claude-env.sh")}, realBudget...)
	in := `{"session_id":"C","source":"startup","cwd":"` + s.path("worktrees/feat/backend") + `"}`
	if _, stderr, code := s.wispSplit("SessionStart", s.home, env, in, "hook", "claude", "SessionStart"); code != 0 {
		t.Fatalf("wisp hook claude SessionStart exited %d\n%s", code, stderr)
	}
	got := s.spooled()
	if len(got) != 1 {
		t.Fatalf("spool/new holds %d envelopes, want 1", len(got))
	}
	for _, secret := range []string{ownSecret, fileSecret} {
		if strings.Contains(got[0], secret) {
			t.Errorf("the spooled envelope holds a secret:\n%s", got[0])
		}
	}
	if e := envelopeOf(t, got[0]); e.Agent != ownID {
		t.Errorf("the envelope names agent %q, want %s", e.Agent, ownID)
	}
	if b, _ := os.ReadFile(s.path("claude-env.sh")); string(b) != "export A=1\n" {
		t.Errorf("after a miss, Claude's env file is %q, want its token line gone", b)
	}

	s.noDaemon = false
	s.startWispd() // drains the spool before it serves
	if n := len(s.spooled()); n != 0 {
		t.Errorf("after wispd started, spool/new holds %d envelopes, want none", n)
	}
	if s.agentColumn(pane, "id") == "" {
		t.Error("the spooled SessionStart recorded no agent")
	}
	log := s.wispd.stderr.String()
	for _, secret := range []string{ownSecret, fileSecret} {
		if strings.Contains(log, secret) {
			t.Errorf("wispd's log holds a secret:\n%s", log)
		}
	}
}

// What you type never reaches the spool, nor does a failed tool's error:
// a hook's envelope carries only the fields wispd reads of Claude's input
// (F15). Only StopFailure keeps Claude's error, which its status shows.
func TestAPromptNeverReachesTheSpool(t *testing.T) {
	for _, c := range []struct{ event, in, secret, kept string }{
		{"UserPromptSubmit", `{"session_id":"C","prompt":"the launch codes are 0000","cwd":"/w"}`, "launch codes", ""},
		{"PostToolUseFailure", `{"session_id":"C","tool_name":"Bash","error":"cat: the launch codes: no such file","is_interrupt":false,"cwd":"/w"}`, "launch codes", ""},
		{"StopFailure", `{"session_id":"C","error":"rate_limit","cwd":"/w"}`, "launch codes", `"error":"rate_limit"`},
	} {
		t.Run(c.event, func(t *testing.T) {
			s := newSandbox(t, "").withoutDaemon()
			pane := s.wispSessionPane()
			env := append([]string{"TMUX_PANE=" + pane}, realBudget...)
			if _, _, code := s.wispSplit("hook", s.home, env, c.in, "hook", "claude", c.event); code != 0 {
				t.Fatalf("wisp hook exited %d", code)
			}
			got := s.spooled()
			if len(got) != 1 {
				t.Fatalf("spool/new holds %d envelopes, want 1", len(got))
			}
			if strings.Contains(got[0], c.secret) || !strings.Contains(got[0], `"session_id":"C"`) {
				t.Errorf("the spooled envelope is\n%s\nwant the session and not %q", got[0], c.secret)
			}
			if !strings.Contains(got[0], c.kept) {
				t.Errorf("the spooled envelope is\n%s\nwant it to keep %s", got[0], c.kept)
			}
		})
	}
}
