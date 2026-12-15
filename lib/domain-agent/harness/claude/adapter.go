package claude

import claudegw "wisp/lib/gateway/claude"

// Adapter is Claude Code's harness.Adapter.
type Adapter struct{}

// Name is the harness's name, as the agent table stores it.
func (Adapter) Name() string { return "claude" }

// Recognises reports whether a process's command line, split into words,
// runs Claude Code (claude.IsClaude).
func (Adapter) Recognises(args []string) bool { return claudegw.IsClaude(args) }
