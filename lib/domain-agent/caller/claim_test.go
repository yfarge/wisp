package caller_test

import (
	"crypto/rand"
	"crypto/sha256"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/caller"
)

// agent1 is an agent's qid, as tokens carry.
const agent1 = "qid::agent:00000000-0000-7000-8000-000000000001"

// claimOf is the claim a request carrying tok makes.
func claimOf(tok string) caller.TokenClaim { return caller.ClaimOf(tok) }

func TestIssueMakesATokenThatParsesAndMatchesItsHash(t *testing.T) {
	tok, hash, err := actor.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, secret, ok := actor.Parse(tok)
	if !ok || id != agent1 {
		t.Fatalf("Parse(%q) = %q, %v", tok, id, ok)
	}
	if hash != sha256.Sum256([]byte(secret)) || hash != actor.HashSecret(secret) {
		t.Fatal("the hash isn't the sha256 of the token's secret")
	}
	if !claimOf(tok).Matches(hash) {
		t.Fatal("the token's claim doesn't match its own hash")
	}
}

func TestMatchesIsFalseForAnotherSecret(t *testing.T) {
	tok, _, err := actor.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := actor.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if claimOf(tok).Matches(other) {
		t.Fatal("a claim matched another token's hash")
	}
	// A claim with no secret matches nothing, not even the hash of "".
	if claimOf("").Matches(actor.HashSecret("")) || claimOf("junk").Matches(actor.HashSecret("")) {
		t.Fatal("a claim without a well-formed token matched")
	}
}
