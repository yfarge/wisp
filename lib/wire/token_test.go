package wire

import (
	"strings"
	"testing"
)

func TestParseAgentToken(t *testing.T) {
	secret := strings.Repeat("A", 22)
	for _, tc := range []struct {
		name, tok, id, secret string
		ok                    bool
	}{
		{"good", "wa1.agent-1." + secret, "agent-1", secret, true},
		{"url-safe secret", "wa1.a." + "ab-_" + strings.Repeat("c", 17) + "w", "a", "ab-_" + strings.Repeat("c", 17) + "w", true},
		{"wrong prefix", "wa2.agent-1." + secret, "", "", false},
		{"two parts", "wa1." + secret, "", "", false},
		{"four parts", "wa1.a.b." + secret, "", "", false},
		{"empty id", "wa1.." + secret, "", "", false},
		{"id with a space", "wa1.a b." + secret, "", "", false},
		{"id too long", "wa1." + strings.Repeat("x", 65) + "." + secret, "", "", false},
		{"id of 64", "wa1." + strings.Repeat("x", 64) + "." + secret, strings.Repeat("x", 64), secret, true},
		{"short secret", "wa1.a." + secret[:21], "", "", false},
		{"long secret", "wa1.a." + secret + "A", "", "", false},
		{"secret not base64url", "wa1.a." + strings.Repeat("+", 22), "", "", false},
		{"secret with padding", "wa1.a." + secret[:20] + "==", "", "", false},
		// The last character carries 4 unused bits, which must be zero: "B" spells
		// the same 16 bytes as "A", and a token has one spelling.
		{"secret with stray trailing bits", "wa1.a." + secret[:21] + "B", "", "", false},
	} {
		id, sec, ok := ParseAgentToken(tc.tok)
		if ok != tc.ok || id != tc.id || sec != tc.secret {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, id, sec, ok, tc.id, tc.secret, tc.ok)
		}
	}
}
