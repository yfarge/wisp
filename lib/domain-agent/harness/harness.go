package harness

import "wisp/lib/domain-agent/harness/claude"

// Adapter is what wisp knows about one agent harness.
type Adapter interface {
	Name() string                  // "claude"
	Recognises(args []string) bool // the process is this harness's agent
}

// Adapters is every harness wisp knows: claude only.
func Adapters() []Adapter { return []Adapter{claude.Adapter{}} }
