package claude

// SettingsFile is where a worktree keeps its Claude Code settings.
const SettingsFile = ".claude/settings.json"

// HookSpec is one hook in a settings file's hooks, as Claude Code reads
// it: {"hooks": {"PreToolUse": [{"matcher": "Edit|Write", "hooks":
// [{"type": "command", "command": "…", "timeout": 60}]}]}}. wispd reads a
// worktree's settings by it, and the router runs the hooks by it.
type HookSpec struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"` // present: the exec form, no shell
	Timeout   float64  `json:"timeout"`
	OnFailure string   `json:"onFailure"` // "block": a failure blocks the call
}
