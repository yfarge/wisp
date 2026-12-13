package caller_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"testing"

	"wisp/lib/domain-agent/caller"
)

// agent1 is an agent's qid, as tokens carry.
const agent1 = "qid::agent:00000000-0000-7000-8000-000000000001"

// claimOf is the claim a request carrying tok makes.
func claimOf(tok string) caller.TokenClaim { return caller.ClaimOf(tok) }

func TestIssueMakesATokenThatParsesAndMatchesItsHash(t *testing.T) {
	tok, hash, err := caller.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, secret, ok := caller.Parse(tok)
	if !ok || id != agent1 {
		t.Fatalf("Parse(%q) = %q, %v", tok, id, ok)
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
	tok, _, err := caller.Issue(agent1, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "wa1." + agent1 + "." + strings.Repeat("_", 21) + "w"; tok != want {
		t.Fatalf("Issue = %q, want %q", tok, want)
	}
	if _, _, err := caller.Issue(agent1, bytes.NewReader(make([]byte, caller.SecretBytes-1))); err == nil {
		t.Fatal("Issue with too few random bytes succeeded")
	}
}

func TestIssueRefusesAnAgentIDTheFormatCantCarry(t *testing.T) {
	for _, id := range []string{"", "a.b", "has space", "agent-1", "qid::pane:00000000-0000-7000-8000-000000000001"} {
		if tok, _, err := caller.Issue(id, rand.Reader); err == nil {
			t.Errorf("Issue(%q) = %q, want an error", id, tok)
		}
	}
}

func TestMatchesIsFalseForAnotherSecret(t *testing.T) {
	tok, _, err := caller.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := caller.Issue(agent1, rand.Reader)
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

// The tokens an env file holds go to wispd as their agent ids and their
// secrets' hashes, never the secrets. What it can't read holds nothing,
// and keeps its place, so wispd's answer names the same lines.
func TestHeldTokensCarryNoSecret(t *testing.T) {
	tok, hash, err := caller.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := caller.Parse(tok)
	held, ok := caller.HeldOf(tok)
	if !ok || held.AgentID != agent1 || !held.Holds(hash) {
		t.Fatalf("HeldOf(token) = %+v, %v; want agent1 holding its hash", held, ok)
	}
	if _, ok := caller.HeldOf("junk"); ok {
		t.Error("HeldOf took a malformed token")
	}
	header := caller.FormatHeld([]caller.HeldToken{held, held})
	if strings.Contains(header, secret) || strings.Contains(header, tok) {
		t.Fatalf("the header %q holds the token's secret", header)
	}
	got := caller.ParseHeld(header + ",junk")
	if len(got) != 3 || got[0] != held || got[1] != held {
		t.Fatalf("ParseHeld = %+v, want the two tokens and a third that holds nothing", got)
	}
	if got[2].Holds(hash) || got[2].Holds([32]byte{}) {
		t.Error("an entry that isn't a token held a hash")
	}
	if caller.ParseHeld("") != nil {
		t.Error("an empty header named tokens")
	}
	if n := len(caller.ParseHeld(strings.Repeat(header+",", 100))); n != caller.MaxHeld {
		t.Errorf("ParseHeld kept %d entries, want at most %d", n, caller.MaxHeld)
	}
}
