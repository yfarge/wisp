package wire

import (
	"strings"
	"testing"
)

func TestParseAgentToken(t *testing.T) {
	secret := strings.Repeat("A", 22)
	const a = "qid::agent:00000000-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		name, tok, id, secret string
		ok                    bool
	}{
		{"good", "wa1." + a + "." + secret, a, secret, true},
		{"url-safe secret", "wa1." + a + "." + "ab-_" + strings.Repeat("c", 17) + "w", a, "ab-_" + strings.Repeat("c", 17) + "w", true},
		{"wrong prefix", "wa2." + a + "." + secret, "", "", false},
		{"two parts", "wa1." + secret, "", "", false},
		{"four parts", "wa1." + a + ".b." + secret, "", "", false},
		{"empty id", "wa1.." + secret, "", "", false},
		{"id with a space", "wa1.a b." + secret, "", "", false},
		{"id that isn't a qid", "wa1.agent-1." + secret, "", "", false},
		{"short secret", "wa1." + a + "." + secret[:21], "", "", false},
		{"long secret", "wa1." + a + "." + secret + "A", "", "", false},
		{"secret not base64url", "wa1." + a + "." + strings.Repeat("+", 22), "", "", false},
		{"secret with padding", "wa1." + a + "." + secret[:20] + "==", "", "", false},
		// The last character carries 4 unused bits, which must be zero: "B" spells
		// the same 16 bytes as "A", and a token has one spelling.
		{"secret with stray trailing bits", "wa1." + a + "." + secret[:21] + "B", "", "", false},
	} {
		id, sec, ok := ParseAgentToken(tc.tok)
		if ok != tc.ok || id != tc.id || sec != tc.secret {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, id, sec, ok, tc.id, tc.secret, tc.ok)
		}
	}
}

// Agent tokens carry the agent's qid. A display id, or another entity's
// qid, isn't an agent's id.
func TestAgentTokenTakesAnAgentQid(t *testing.T) {
	secret := strings.Repeat("A", 22)
	const agent = "qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff"
	id, sec, ok := ParseAgentToken("wa1." + agent + "." + secret)
	if !ok || id != agent || sec != secret {
		t.Errorf("ParseAgentToken = (%q, %q, %v), want (%q, %q, true)", id, sec, ok, agent, secret)
	}
	for _, id := range []string{"k7wq2m3x", "qid::pane:01a2554f-7380-7fff-bfff-ffffffffffff"} {
		if got, _, ok := ParseAgentToken("wa1." + id + "." + secret); ok {
			t.Errorf("ParseAgentToken took %q as an agent id: %q", id, got)
		}
	}
}
