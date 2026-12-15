package caller

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"wisp/lib/common/qid"
)

const (
	tokenPrefix = "wa1"
	secretLen   = 22 // SecretBytes in unpadded base64url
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
	if _, _, ok := Parse(token); !ok {
		return "", [32]byte{}, fmt.Errorf("agent id %q can't go in a token: it must be an agent's qid", agentID)
	}
	return token, HashSecret(secret), nil
}

// HashSecret is the sha256 of a token's secret, as it is stored.
func HashSecret(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

// Parse splits wa1.<agent-id>.<secret>. The agent id is the agent's qid,
// qid::agent:<uuidv7>, which has no '.' or space; the secret is 22 base64url
// characters (16 bytes). It checks the shape only.
func Parse(tok string) (agentID, secret string, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != tokenPrefix {
		return "", "", false
	}
	id, sec := parts[1], parts[2]
	if _, err := qid.ParseOf[qid.Agent](id); err != nil {
		return "", "", false
	}
	if len(sec) != secretLen {
		return "", "", false
	}
	// Strict: the unused bits must be zero, so each secret has one spelling.
	raw, err := base64.RawURLEncoding.Strict().DecodeString(sec)
	if err != nil || len(raw) != SecretBytes {
		return "", "", false
	}
	return id, sec, true
}
