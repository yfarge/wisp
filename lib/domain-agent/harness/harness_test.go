package harness_test

import (
	"testing"

	"wisp/lib/domain-agent/harness"
)

func TestAdaptersAreClaude(t *testing.T) {
	var names []string
	for _, a := range harness.Adapters() {
		names = append(names, a.Name())
	}
	if len(names) != 1 || names[0] != "claude" {
		t.Errorf("Adapters() = %v, want [claude]", names)
	}
}
