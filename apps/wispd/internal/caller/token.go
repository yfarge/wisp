package caller

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"

	"wisp/lib/wire"
)

// SecretBytes is how many random bytes a token's secret carries.
const SecretBytes = 16

// Issue makes wa1.<agentID>.<secret> and the sha256 of its secret. It refuses
// an agent id the token's format can't carry.
func Issue(agentID string, rand io.Reader) (token string, hash [32]byte, err error) {
	raw := make([]byte, SecretBytes)
	if _, err := io.ReadFull(rand, raw); err != nil {
		return "", [32]byte{}, fmt.Errorf("make a token secret: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	token = "wa1." + agentID + "." + secret
	if _, _, ok := wire.ParseAgentToken(token); !ok {
		return "", [32]byte{}, fmt.Errorf("agent id %q can't go in a token: it must be 1 to 64 printable characters without '.' or space", agentID)
	}
	return token, HashSecret(secret), nil
}

// HashSecret is the sha256 of a token's secret, as it is stored.
func HashSecret(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

// TokenClaim is what a request's Wisp-Agent header says. Nothing checks it
// against a stored hash until 7b adds agent.token_hash.
type TokenClaim struct {
	Sent, WellFormed bool
	AgentID          string
	secret           string
}

// claimOf reads a Wisp-Agent header. A malformed token keeps no agent id.
func claimOf(header string) TokenClaim {
	if header == "" {
		return TokenClaim{}
	}
	id, secret, ok := wire.ParseAgentToken(header)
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
	got := HashSecret(t.secret)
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
