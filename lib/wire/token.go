package wire

import (
	"encoding/base64"
	"strings"
)

const (
	tokenPrefix    = "wa1"
	maxAgentIDLen  = 64
	secretLen      = 22 // 16 bytes in unpadded base64url
	secretByteSize = 16
)

// ParseAgentToken splits wa1.<agent-id>.<secret>. The agent id is 1-64
// printable ASCII characters without '.' or space; the secret is 22
// base64url characters (16 bytes). It checks the shape only.
func ParseAgentToken(tok string) (agentID, secret string, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != tokenPrefix {
		return "", "", false
	}
	id, sec := parts[1], parts[2]
	if id == "" || len(id) > maxAgentIDLen {
		return "", "", false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; c <= ' ' || c > '~' {
			return "", "", false
		}
	}
	if len(sec) != secretLen {
		return "", "", false
	}
	// Strict: the unused bits must be zero, so each secret has one spelling.
	raw, err := base64.RawURLEncoding.Strict().DecodeString(sec)
	if err != nil || len(raw) != secretByteSize {
		return "", "", false
	}
	return id, sec, true
}
