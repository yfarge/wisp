package caller_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"net/http/httptest"
	"strings"
	"testing"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/wire"
)

// claimOf is the claim a request carrying tok makes.
func claimOf(tok string) caller.TokenClaim {
	r := httptest.NewRequest("GET", wire.PathHealth, nil)
	r.Header.Set(wire.HeaderAgent, tok)
	return caller.FromRequest(r, caller.Peer{}).Token
}

func TestIssueMakesATokenThatParsesAndMatchesItsHash(t *testing.T) {
	tok, hash, err := caller.Issue("agent-1", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, secret, ok := wire.ParseAgentToken(tok)
	if !ok || id != "agent-1" {
		t.Fatalf("ParseAgentToken(%q) = %q, %v", tok, id, ok)
	}
	if hash != sha256.Sum256([]byte(secret)) || hash != caller.HashSecret(secret) {
		t.Fatal("the hash isn't the sha256 of the token's secret")
	}
	if !claimOf(tok).Matches(hash) {
		t.Fatal("the token's claim doesn't match its own hash")
	}
}

func TestIssueReadsSecretBytesFromRand(t *testing.T) {
	src := bytes.NewReader(bytes.Repeat([]byte{0xff}, caller.SecretBytes))
	tok, _, err := caller.Issue("a", src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "wa1.a." + strings.Repeat("_", 21) + "w"; tok != want {
		t.Fatalf("Issue = %q, want %q", tok, want)
	}
	if _, _, err := caller.Issue("a", bytes.NewReader(make([]byte, caller.SecretBytes-1))); err == nil {
		t.Fatal("Issue with too few random bytes succeeded")
	}
}

func TestIssueRefusesAnAgentIDTheFormatCantCarry(t *testing.T) {
	for _, id := range []string{"", "a.b", "has space", strings.Repeat("x", 65)} {
		if tok, _, err := caller.Issue(id, rand.Reader); err == nil {
			t.Errorf("Issue(%q) = %q, want an error", id, tok)
		}
	}
}

func TestMatchesIsFalseForAnotherSecret(t *testing.T) {
	tok, _, err := caller.Issue("agent-1", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := caller.Issue("agent-1", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if claimOf(tok).Matches(other) {
		t.Fatal("a claim matched another token's hash")
	}
	// A claim with no secret matches nothing, not even the hash of "".
	if claimOf("").Matches(caller.HashSecret("")) || claimOf("junk").Matches(caller.HashSecret("")) {
		t.Fatal("a claim without a well-formed token matched")
	}
}
