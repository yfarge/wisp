package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

// A call's fingerprint is its tool and input, hashed: the same call, its
// keys in another order, has the same one, and another command or tool
// another. A call with no input has none, so it matches no prompt.
func TestAFingerprintIsTheToolAndItsInput(t *testing.T) {
	a := Fingerprint("Bash", json.RawMessage(`{"command":"ls","description":"list","timeout":5000}`))
	if a == "" || len(a) != 64 {
		t.Fatalf("Fingerprint = %q, want a sha256 in hex", a)
	}
	if b := Fingerprint("Bash", json.RawMessage(`{ "timeout": 5000, "description":"list", "command":"ls" }`)); b != a {
		t.Errorf("the same input in another order: %q, want %q", b, a)
	}
	if b := Fingerprint("Bash", json.RawMessage(`{"command":"ls -a","description":"list","timeout":5000}`)); b == a {
		t.Error("another command has the same fingerprint")
	}
	if b := Fingerprint("Monitor", json.RawMessage(`{"command":"ls","description":"list","timeout":5000}`)); b == a {
		t.Error("another tool has the same fingerprint")
	}
	for _, in := range []string{``, `null`, `not json`} {
		if got := Fingerprint("Bash", json.RawMessage(in)); got != "" {
			t.Errorf("Fingerprint(%q) = %q, want none", in, got)
		}
	}
}

// A call whose job runs on after it is a background one: Monitor's, one
// with run_in_background that isn't false, and one whose result names a
// background task (a call you moved to the background with Ctrl+B).
// Claude Code documents no such field of Bash's result, so any key that
// names a background, with a value, counts.
func TestABackgroundCallIsKnownByItsToolInputOrResult(t *testing.T) {
	for _, c := range []struct {
		tool, input, response string
		want                  bool
	}{
		{"Bash", `{"command":"ls"}`, `{"stdout":"a","stderr":"","interrupted":false,"isImage":false}`, false},
		{"Bash", `{"command":"ls","run_in_background":false}`, ``, false},
		{"Bash", `{"command":"ls","run_in_background":null}`, ``, false},
		{"Bash", `{"command":"ls","run_in_background":true}`, ``, true},
		{"Bash", `{"command":"ls","run_in_background":"yes"}`, ``, true},
		{"Agent", `{"prompt":"go","run_in_background":true}`, ``, true},
		{"Monitor", `{"command":"tail -f log"}`, ``, true},
		{"Bash", `{"command":"npm test"}`, `{"stdout":"","backgroundTaskId":"b1"}`, true},
		{"Bash", `{"command":"npm test"}`, `{"stdout":"","backgroundedByUser":true}`, true},
		{"Bash", `{"command":"npm test"}`, `{"stdout":"","backgroundTaskId":""}`, false},
		{"Bash", `{"command":"npm test"}`, `{"stdout":"","backgroundTaskId":null}`, false},
		{"Bash", `{"command":"npm test"}`, `"a string result"`, false},
		{"Bash", `not json`, ``, true},
	} {
		if got := Background(c.tool, json.RawMessage(c.input), json.RawMessage(c.response)); got != c.want {
			t.Errorf("Background(%s, %s, %s) = %v, want %v", c.tool, c.input, c.response, got, c.want)
		}
	}
}

// ParseInput reads what the calls in flight need of a hook's call, the
// subagent, the fingerprint and whether it runs in the background, and
// keeps none of its input or result, which are never posted.
func TestParseInputKeepsWhatNamesTheCallAndNotTheCall(t *testing.T) {
	in, err := ParseInput(strings.NewReader(`{"session_id":"S","tool_name":"Bash","agent_id":"sub1",
		"tool_input":{"command":"secret-command"},"tool_response":{"stdout":"secret-output","backgroundTaskId":"b1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if in.AgentID != "sub1" || in.Fingerprint != Fingerprint("Bash", json.RawMessage(`{"command":"secret-command"}`)) || !in.Background {
		t.Errorf("ParseInput = %+v, want the subagent, the fingerprint and the background", in)
	}
	b, _ := json.Marshal(in)
	if strings.Contains(string(b), "secret") {
		t.Errorf("the posted input %s holds the call", b)
	}
}
