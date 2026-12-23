package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
)

func TestEveryCodeHasAnExitCode(t *testing.T) {
	for _, c := range errs.Codes() {
		if _, ok := exitCodes[c]; !ok {
			t.Errorf("code %q has no exit code in exitCodes", c)
		}
	}
}

func TestNoCodeExitsTwo(t *testing.T) {
	for c, n := range exitCodes {
		if n == 0 || n == 2 {
			t.Errorf("exitCodes[%q] = %d; a failure must not exit 0, and 2 means block to Claude Code", c, n)
		}
	}
}

func TestMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"plain error", errors.New("boom"), "wisp: boom\n"},
		{"coded error", errs.New(errs.NotFound, "no task called x"), "wisp: no task called x\n"},
		{"usage text", errs.UsageText("usage: wisp list [--all] [--json]"), "usage: wisp list [--all] [--json]\n"},
		{"usage text with its own newline", errs.UsageText("unknown command: x\n"), "unknown command: x\n\n"},
		{"wrapped usage text", fmt.Errorf("a: %w", errs.UsageText("u")), "wisp: a: u\n"},
		{"quiet", errs.Quiet(errs.Internal), ""},
		{"multi-line", errors.New("can't rename a to b:\n  x"), "wisp: can't rename a to b:\n  x\n"},
	}
	for _, c := range cases {
		if got := Message(c.err); got != c.want {
			t.Errorf("%s: Message = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Errorf("ExitCode(nil) = %d, want 0", got)
	}
	for _, c := range errs.Codes() {
		if got := ExitCode(errs.Quiet(c)); got != 1 {
			t.Errorf("ExitCode(%q) = %d, want 1", c, got)
		}
	}
	if got := ExitCode(errors.New("boom")); got != 1 {
		t.Errorf("ExitCode(plain error) = %d, want 1", got)
	}
	if got := ExitCode(errs.Quiet("not-a-code")); got != 1 {
		t.Errorf("ExitCode(unknown code) = %d, want 1", got)
	}
}

func TestFinishWritesAndReturns(t *testing.T) {
	var b bytes.Buffer
	if got := Finish(errs.Quiet(errs.Usage), &b); got != 1 || b.Len() != 0 {
		t.Errorf("Finish(quiet) = %d, wrote %q; want 1 and nothing", got, b.String())
	}
	var b2 bytes.Buffer
	if got := Finish(nil, &b2); got != 0 || b2.Len() != 0 {
		t.Errorf("Finish(nil) = %d, wrote %q; want 0 and nothing", got, b2.String())
	}
	var b3 bytes.Buffer
	if got := Finish(errs.New(errs.Conflict, "x exists"), &b3); got != 1 || b3.String() != "wisp: x exists\n" {
		t.Errorf("Finish(conflict) = %d, wrote %q; want 1 and the message", got, b3.String())
	}
}

// A refusal in a terminal that carries an agent's variables says which,
// and how to clear them; nothing else gets the hint, and nor does output
// that isn't a terminal.
func TestAgentHintNamesTheVariablesSet(t *testing.T) {
	refused := errs.New(errs.RefusedForAgent, "agents can't x")
	for _, name := range []string{actor.EnvAIAgent, actor.EnvToken} {
		t.Setenv(name, "") // as good as unset
	}
	if got := agentHint(refused); got != "" {
		t.Errorf("with neither set: %q, want nothing", got)
	}
	t.Setenv(actor.EnvAIAgent, "claude-code")
	if got, want := agentHint(refused), "wisp: this terminal looks like an agent's, since AI_AGENT is set in it; if you aren't one, run: unset AI_AGENT\n"; got != want {
		t.Errorf("with AI_AGENT: %q, want %q", got, want)
	}
	if got := agentHint(errs.New(errs.NotFound, "x")); got != "" {
		t.Errorf("for another error: %q, want nothing", got)
	}
	var out bytes.Buffer
	Finish(refused, &out)
	if strings.Contains(out.String(), "unset") {
		t.Errorf("the hint went to something that isn't a terminal: %q", out.String())
	}
	t.Setenv(actor.EnvToken, "x")
	if got := agentHint(refused); !strings.HasSuffix(got, "unset AI_AGENT WISP_AGENT\n") || !strings.Contains(got, "AI_AGENT and WISP_AGENT are set") {
		t.Errorf("with both: %q", got)
	}
}
