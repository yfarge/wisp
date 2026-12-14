package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Fingerprint hashes a tool call's tool and input: Claude sends a call's
// PermissionRequest no tool_use_id, so a prompt is told to be a call's by
// its fingerprint. The input is read as JSON and written again, its keys
// sorted, so their order doesn't count. A call with no input, or input
// that isn't JSON, has none ("").
func Fingerprint(toolName string, toolInput json.RawMessage) string {
	if len(bytes.TrimSpace(toolInput)) == 0 {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(toolInput))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || v == nil {
		return ""
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(toolName+"\x00"), canon...))
	return hex.EncodeToString(sum[:])
}

// Background reports whether a tool call's job runs on after the call
// ends: Monitor's; one whose input sets run_in_background to anything but
// false or null; and one whose result names a background task, as a call
// moved to the background (Ctrl+B) may. Claude Code documents no such
// field of a result (Bash's has stdout, stderr, interrupted and isImage),
// so any key of the result whose name holds "background", with a value
// that isn't false, null, "" or 0, counts. Input that isn't JSON counts.
func Background(toolName string, toolInput, toolResponse json.RawMessage) bool {
	if toolName == "Monitor" {
		return true
	}
	if len(bytes.TrimSpace(toolInput)) > 0 {
		var in map[string]json.RawMessage
		if json.Unmarshal(toolInput, &in) != nil {
			return true
		}
		if set(in["run_in_background"]) {
			return true
		}
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(toolResponse, &out) != nil {
		return false // no result, or one that is no object: it names no task
	}
	for k, v := range out {
		if strings.Contains(strings.ToLower(k), "background") && set(v) {
			return true
		}
	}
	return false
}

// set reports whether a JSON value is there and isn't false, null, "" or 0.
func set(v json.RawMessage) bool {
	switch s := string(bytes.TrimSpace(v)); s {
	case "", "false", "null", `""`, "0":
		return false
	}
	return true
}
