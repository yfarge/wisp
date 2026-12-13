package command

import (
	"reflect"
	"testing"

	"wisp/lib/common/errs"
)

// wisp agent takes a harness wisp knows, --, and the command to run.
func TestAgentArgs(t *testing.T) {
	for _, c := range []struct {
		args    []string
		harness string
		argv    []string
	}{
		{[]string{"claude", "--", "claude", "--resume", "abc"}, "claude", []string{"claude", "--resume", "abc"}},
		{[]string{"claude", "--", "sh", "-c", "x -- y"}, "claude", []string{"sh", "-c", "x -- y"}},
	} {
		h, argv, err := agentArgs(c.args)
		if err != nil || h != c.harness || !reflect.DeepEqual(argv, c.argv) {
			t.Errorf("agentArgs(%q) = %q, %q, %v; want %q, %q", c.args, h, argv, err, c.harness, c.argv)
		}
	}
	for _, args := range [][]string{
		nil,
		{"claude"},
		{"claude", "--"},
		{"claude", "claude"},
		{"other", "--", "x"},
	} {
		if _, _, err := agentArgs(args); errs.CodeOf(err) != errs.Usage {
			t.Errorf("agentArgs(%q) = %v, want a usage error", args, err)
		}
	}
}
