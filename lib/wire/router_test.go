package wire

import (
	"encoding/json"
	"testing"
)

// The router's call and wispd's answer, as they cross the wire.
func TestTheRoutersCallAndAnswerKeepTheirShape(t *testing.T) {
	call := RouterCall{Event: "PreToolUse", Cwd: "/t/feat", Input: json.RawMessage(`{"tool_name":"Bash"}`)}
	if b, _ := json.Marshal(call); string(b) != `{"event":"PreToolUse","cwd":"/t/feat","input":{"tool_name":"Bash"}}` {
		t.Errorf("RouterCall = %s", b)
	}
	ans := RouterAnswer{Task: "feat", Repos: []RouterRepo{
		{Name: "backend", Dir: "/t/feat/backend", Hooks: json.RawMessage(`[{"command":"a"}]`), Rule: &RouterRule{Decision: "deny", Rule: "permissions.deny: Bash(rm *)"}},
		{Name: "frontend", Dir: "/t/feat/frontend", Error: "unexpected end of JSON input"},
	}}
	want := `{"task":"feat","repos":[` +
		`{"name":"backend","dir":"/t/feat/backend","hooks":[{"command":"a"}],"rule":{"decision":"deny","rule":"permissions.deny: Bash(rm *)"}},` +
		`{"name":"frontend","dir":"/t/feat/frontend","hooks":null,"error":"unexpected end of JSON input"}]}`
	if b, _ := json.Marshal(ans); string(b) != want {
		t.Errorf("RouterAnswer = %s\nwant %s", b, want)
	}
	blocked := RouterBlocked{Event: "PreToolUse", Tool: "Bash", Cwd: "/t", Blocks: []RouterBlock{{Repo: "backend", Hook: "h", Target: "x"}}}
	if b, _ := json.Marshal(blocked); string(b) != `{"event":"PreToolUse","tool":"Bash","cwd":"/t","blocks":[{"repo":"backend","hook":"h","target":"x"}]}` {
		t.Errorf("RouterBlocked = %s", b)
	}
	if b, _ := json.Marshal(RouterFailed{Event: "PreToolUse", Error: "boom"}); string(b) != `{"event":"PreToolUse","error":"boom"}` {
		t.Errorf("RouterFailed = %s", b)
	}
}

// NewRouterRepo builds a repo of wispd's answer: a rule only when the
// repo's rules decided.
func TestNewRouterRepoGivesARuleOnlyWhenTheRulesDecided(t *testing.T) {
	r := NewRouterRepo("backend", "/t/backend", json.RawMessage(`[]`), "bad", "deny", "permissions.deny: Bash(rm *)")
	if r.Name != "backend" || r.Dir != "/t/backend" || string(r.Hooks) != `[]` || r.Error != "bad" ||
		r.Rule == nil || *r.Rule != (RouterRule{Decision: "deny", Rule: "permissions.deny: Bash(rm *)"}) {
		t.Errorf("NewRouterRepo = %+v (rule %+v)", r, r.Rule)
	}
	if r := NewRouterRepo("backend", "/t/backend", nil, "", "", ""); r.Rule != nil {
		t.Errorf("with no decision, rule = %+v, want none", r.Rule)
	}
}
