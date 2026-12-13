package caller

import (
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"wisp/lib/common/qid"
)

// MaxHeld is the most held tokens ParseHeld reads from one header.
const MaxHeld = 64

// HeldToken is a token a harness's env file holds, as it travels to wispd:
// its agent id and its secret's hash, never the secret.
type HeldToken struct {
	AgentID string
	Hash    [32]byte
	ok      bool
}

// HeldOf reads one env-file token. A malformed one holds nothing.
func HeldOf(tok string) (HeldToken, bool) {
	id, secret, ok := Parse(tok)
	if !ok {
		return HeldToken{}, false
	}
	return HeldToken{AgentID: id, Hash: HashSecret(secret), ok: true}, true
}

// Holds reports whether the token is hash's, in constant time. One that
// isn't a token holds nothing.
func (h HeldToken) Holds(hash [32]byte) bool {
	return h.ok && subtle.ConstantTimeCompare(h.Hash[:], hash[:]) == 1
}

// Format names the token's agent, never its hash, for every verb.
func (h HeldToken) Format(f fmt.State, _ rune) {
	if !h.ok {
		_, _ = io.WriteString(f, "no token")
		return
	}
	_, _ = io.WriteString(f, "agent "+h.AgentID)
}

// FormatHeld writes held tokens for HeaderHeldTokens: id=hash entries,
// comma-separated, in order. One that isn't a token is written "-".
func FormatHeld(held []HeldToken) string {
	parts := make([]string, len(held))
	for i, h := range held {
		if !h.ok {
			parts[i] = "-"
			continue
		}
		parts[i] = h.AgentID + "=" + hex.EncodeToString(h.Hash[:])
	}
	return strings.Join(parts, ",")
}

// ParseHeld reads a HeaderHeldTokens value, at most MaxHeld entries. An
// entry it can't read holds nothing but keeps its place, so a verdict's
// indexes name the same lines.
func ParseHeld(header string) []HeldToken {
	if header == "" {
		return nil
	}
	parts := strings.SplitN(header, ",", MaxHeld+1)
	if len(parts) > MaxHeld {
		parts = parts[:MaxHeld]
	}
	out := make([]HeldToken, len(parts))
	for i, p := range parts {
		id, hash, found := strings.Cut(strings.TrimSpace(p), "=")
		if !found {
			continue
		}
		if _, err := qid.ParseOf[qid.Agent](id); err != nil {
			continue
		}
		raw, err := hex.DecodeString(hash)
		if err != nil || len(raw) != 32 {
			continue
		}
		h := HeldToken{AgentID: id, ok: true}
		copy(h.Hash[:], raw)
		out[i] = h
	}
	return out
}
