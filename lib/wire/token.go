package wire

import (
	"encoding/base64"
	"strings"

	"wisp/lib/common/qid"
)

const (
	tokenPrefix    = "wa1"
	secretLen      = 22 // 16 bytes in unpadded base64url
	secretByteSize = 16
)

// ParseAgentToken splits wa1.<agent-id>.<secret>. The agent id is the
// agent's qid, qid::agent:<uuidv7>, which has no '.' or space; the secret is
// 22 base64url characters (16 bytes). It checks the shape only.
func ParseAgentToken(tok string) (agentID, secret string, ok bool) {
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
	if err != nil || len(raw) != secretByteSize {
		return "", "", false
	}
	return id, sec, true
}
