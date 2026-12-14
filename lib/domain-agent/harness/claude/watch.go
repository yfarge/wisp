package claude

import (
	"context"
	"time"

	"wisp/lib/gateway/tmux"
)

const (
	// startLimit is how long a resumed agent may take to start: on
	// resume --all, dozens of shells start at once.
	startLimit = 30 * time.Second
	// grace: a resumed agent back at the shell this soon failed.
	grace      = 2 * time.Second
	watchEvery = 200 * time.Millisecond
)

// shells are the foreground commands of a pane at its shell.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "-zsh": true, "-bash": true}

// WatchResumed watches tmuxPane, whose agent's resume command was just
// typed, and reports whether the resume failed (resumeFailed): the agent
// never left the shell, or was back at it at once. A pane that is gone,
// or a watch that ctx ends first, didn't fail.
func WatchResumed(ctx context.Context, tmuxPane string) bool {
	foreground := func() (string, error) { return tmux.DisplayMessage(tmuxPane, "#{pane_current_command}") }
	sleep := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	return resumeFailed(foreground, time.Now, sleep)
}

// resumeFailed watches a pane whose agent's resume command was just typed.
// The agent failed when it never leaves the shell within startLimit, or
// is back at the shell within grace of starting; either way the pane is
// at a shell then. foreground reads the pane's foreground command; an
// error means the pane is gone. sleep waits, and reports false when the
// watch must stop: it then reports no failure.
func resumeFailed(foreground func() (string, error), now func() time.Time, sleep func(time.Duration) bool) bool {
	atShell := func() (shell, gone bool) {
		cur, err := foreground()
		return err == nil && shells[cur], err != nil
	}

	deadline := now().Add(startLimit)
	for {
		shell, gone := atShell()
		if gone {
			return false
		}
		if !shell {
			break // the agent started
		}
		if now().After(deadline) {
			return true // it never started, or exited before it was seen
		}
		if !sleep(watchEvery) {
			return false
		}
	}

	deadline = now().Add(grace)
	for now().Before(deadline) {
		if !sleep(watchEvery) {
			return false
		}
		shell, gone := atShell()
		if gone {
			return false
		}
		if shell {
			return true
		}
	}
	return false
}
