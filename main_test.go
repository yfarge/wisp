package main

import (
	"slices"
	"testing"
)

func TestVerboseIsWispsOnlyBeforeDashDash(t *testing.T) {
	args, verbose := takeVerbose([]string{"pane", "set-resume", "-v", "--", "myagent", "-v", "--resume", "x"})
	if !verbose {
		t.Error("-v before -- isn't taken")
	}
	if want := []string{"pane", "set-resume", "--", "myagent", "-v", "--resume", "x"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
}
