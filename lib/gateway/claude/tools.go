package claude

import (
	"encoding/json"
	"slices"
)

// ToolEvents are the hook events about a tool call: the ones wisp's hook
// router is registered for, as a tool call can be routed to a repo.
var ToolEvents = []string{"PreToolUse", "PostToolUse"}

// pathTools are Claude Code's file tools and the key of the path each
// works on in its tool_input.
var pathTools = map[string]string{
	"Read": "file_path", "Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path",
	"NotebookEdit": "notebook_path", "NotebookRead": "notebook_path",
	"Glob": "path", "Grep": "path", "LS": "path",
}

// PathKey is the key in a file tool's tool_input of the path it works on:
// "" for a tool with no path.
func PathKey(tool string) string { return pathTools[tool] }

// MayTarget reports whether a call could be about a repo at all, from the
// call alone: a tool event, for a file tool or Bash. The router answers
// the rest without asking which task the call is in.
func MayTarget(event string, input []byte) bool {
	if !slices.Contains(ToolEvents, event) {
		return false
	}
	var in struct {
		Tool string `json:"tool_name"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	return in.Tool == "Bash" || PathKey(in.Tool) != ""
}
