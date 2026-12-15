package caller

import (
	"crypto/subtle"
	"fmt"
	"io"

	"wisp/lib/common/actor"
)

// TokenClaim is what a request's Wisp-Agent header says. Matches checks it
// against an agent's stored hash.
type TokenClaim struct {
	Sent, WellFormed bool
	AgentID          string
	secret           string
}

// ClaimOf reads a Wisp-Agent header. A malformed token keeps no agent id.
func ClaimOf(header string) TokenClaim {
	if header == "" {
		return TokenClaim{}
	}
	id, secret, ok := actor.Parse(header)
	if !ok {
		return TokenClaim{Sent: true}
	}
	return TokenClaim{Sent: true, WellFormed: true, AgentID: id, secret: secret}
}

// Matches reports whether the claim's secret hashes to hash, in constant time.
// A claim without a well-formed token matches nothing.
func (t TokenClaim) Matches(hash [32]byte) bool {
	if !t.WellFormed {
		return false
	}
	got := actor.HashSecret(t.secret)
	return subtle.ConstantTimeCompare(got[:], hash[:]) == 1
}

// String names the claim's agent id, never its secret.
func (t TokenClaim) String() string {
	switch {
	case !t.Sent:
		return "no token"
	case !t.WellFormed:
		return "a malformed token"
	}
	return "agent " + t.AgentID
}

// Format prints String for every verb, %#v and %x included, so no format
// reaches the secret.
func (t TokenClaim) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, t.String()) }
