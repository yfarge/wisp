package claude

import (
	"strings"
	"testing"
)

func TestAdapterRecognisesClaudesProcesses(t *testing.T) {
	for _, c := range []struct {
		args string
		want bool
	}{
		{"claude", true},
		{"/usr/local/bin/claude --model opus", true},
		{"node /opt/claude-code/bin/claude --resume abc", true},
		{"-zsh", false},
		{"sh -c claude", false},
		{"wisp agent claude -- claude", false},
		{"", false},
	} {
		if got := (Adapter{}).Recognises(strings.Fields(c.args)); got != c.want {
			t.Errorf("Recognises(%q) = %v, want %v", c.args, got, c.want)
		}
	}
	if got := (Adapter{}).Name(); got != "claude" {
		t.Errorf("Name() = %q, want claude", got)
	}
}
