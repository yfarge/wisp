package claude

import (
	"os"
	"testing"
	"time"
)

// A resumed agent failed when it's back at the shell soon after it
// started, or never starts; a shell slow to start (many at once on
// resume --all) isn't a failure, and neither is an agent quit later.
func TestResumeFailedTellsASlowStartFromAnExit(t *testing.T) {
	sec := func(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }
	// pane gives the pane's foreground command at each moment.
	cases := []struct {
		name   string
		pane   func(at time.Duration) string
		failed bool
	}{
		{"the shell takes 4 s to start, then the agent runs", func(at time.Duration) string {
			if at < sec(4) {
				return "zsh"
			}
			return "claude"
		}, false},
		{"the agent exits a second after it started", func(at time.Duration) string {
			if at >= sec(0.5) && at < sec(1.5) {
				return "claude"
			}
			return "zsh"
		}, true},
		{"the agent never starts", func(time.Duration) string { return "zsh" }, true},
		{"you quit the agent after 10 s", func(at time.Duration) string {
			if at >= sec(0.5) && at < sec(10) {
				return "claude"
			}
			return "-zsh"
		}, false},
		{"the pane is gone", func(time.Duration) string { return "" }, false},
	}
	for _, c := range cases {
		var at time.Duration
		start := time.Unix(0, 0)
		foreground := func() (string, error) {
			if cmd := c.pane(at); cmd != "" {
				return cmd, nil
			}
			return "", os.ErrNotExist
		}
		now := func() time.Time { return start.Add(at) }
		sleep := func(d time.Duration) bool { at += d; return true }
		if got := resumeFailed(foreground, now, sleep); got != c.failed {
			t.Errorf("%s: failed = %v, want %v", c.name, got, c.failed)
		}
	}
}

// A watch whose context ends stops, and says the resume didn't fail:
// wispd stopping mustn't mark an agent failed.
func TestAWatchStoppedEarlySaysNothingFailed(t *testing.T) {
	foreground := func() (string, error) { return "zsh", nil }
	if resumeFailed(foreground, time.Now, func(time.Duration) bool { return false }) {
		t.Error("a watch stopped while the pane was at its shell says the resume failed")
	}
}
